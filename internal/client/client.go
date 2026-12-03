// Package client is the HubSpot HTTP client used by the provider.
// It handles authentication, rate limiting, and 429 retry with Retry-After.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// apiVersion pins the HubSpot date-based API version used for the CRM
// definition endpoints (schemas, properties, pipelines). Bumping this single
// constant moves the provider to a newer HubSpot API generation. See
// https://developers.hubspot.com/docs/api-reference for available versions.
const apiVersion = "2026-03"

const (
	defaultBaseURL = "https://api.hubapi.com"
	// HubSpot private app limit: 100 req / 10s = 10/s. Leave headroom.
	defaultRPS   = 9
	defaultBurst = 9
	maxRetries   = 5
)

// DestroyBehavior controls what happens when an archive-only resource
// (e.g., hubspot_property) is destroyed.
type DestroyBehavior string

const (
	DestroyArchive DestroyBehavior = "archive"
	DestroyError   DestroyBehavior = "error"
)

// BackoffFunc returns how long to wait before retry attempt `attempt`
// (0-indexed) given the server's Retry-After header value (may be empty).
type BackoffFunc func(attempt int, retryAfter string) time.Duration

// Client is the HubSpot API client.
type Client struct {
	httpClient      *http.Client
	baseURL         string
	token           string
	limiter         *rate.Limiter
	backoff         BackoffFunc
	DestroyBehavior DestroyBehavior
	userAgent       string

	// purgeVerifyDelays is the read-back schedule PurgeCustomObjectSchema polls
	// on. Empty means defaultPurgeVerifyDelays.
	purgeVerifyDelays []time.Duration

	// pipelineLocks serialises mutating stage operations per pipeline. A HubSpot
	// pipeline is a single document and its stage writes are an internal
	// read-modify-write on it; concurrent stage creates/updates/deletes on the
	// SAME pipeline clobber one another (lost updates - the API returns a created
	// stage id that never wins the merge and is absent on the next read). OpenTofu
	// applies sibling resources in parallel, so without this the per-stage writes
	// race. Keyed by "<objectType>/<pipelineID>" so different pipelines still run
	// concurrently. Value is *sync.Mutex.
	pipelineLocks sync.Map
}

// LockPipeline serialises mutating stage operations for a single pipeline. It
// blocks until the lock is acquired and returns a release func; call it (e.g.
// via defer) once the mutation has completed. Reads do not need to lock.
func (c *Client) LockPipeline(objectType, pipelineID string) func() {
	key := objectType + "/" + pipelineID
	m, _ := c.pipelineLocks.LoadOrStore(key, &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// Config configures a new Client.
type Config struct {
	AccessToken     string
	BaseURL         string
	DestroyBehavior DestroyBehavior
	UserAgent       string
	// HTTPClient overrides the default *http.Client. Optional.
	HTTPClient *http.Client
	// Limiter overrides the default rate limiter. Optional; tests use this
	// to remove the 9 rps cap.
	Limiter *rate.Limiter
	// Backoff overrides the retry backoff schedule. Optional; tests use this
	// to avoid real-time sleeps. Receives the response Retry-After header.
	Backoff BackoffFunc
	// PurgeVerifyDelays overrides how long PurgeCustomObjectSchema waits before
	// each read-back of a purged schema. Optional; tests pass an all-zero
	// schedule to keep the poll loop but drop the real-time sleeps. Empty
	// selects the default schedule, so it cannot be used to skip the read-back.
	PurgeVerifyDelays []time.Duration
}

// New constructs a Client.
func New(cfg Config) *Client {
	base := cfg.BaseURL
	if base == "" {
		base = defaultBaseURL
	}
	db := cfg.DestroyBehavior
	if db == "" {
		db = DestroyArchive
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	lim := cfg.Limiter
	if lim == nil {
		lim = rate.NewLimiter(rate.Limit(defaultRPS), defaultBurst)
	}
	bo := cfg.Backoff
	if bo == nil {
		bo = defaultBackoff
	}
	return &Client{
		httpClient:        hc,
		baseURL:           base,
		token:             cfg.AccessToken,
		limiter:           lim,
		backoff:           bo,
		DestroyBehavior:   db,
		userAgent:         cfg.UserAgent,
		purgeVerifyDelays: cfg.PurgeVerifyDelays,
	}
}

// Do executes an HTTP request, marshalling body and unmarshalling out.
// out may be nil. body may be nil.
func (c *Client) Do(ctx context.Context, method, path string, body, out any) error {
	var reqBody []byte
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("marshal request body: %w", err)
		}
		reqBody = b
	}

	url := c.baseURL + path

	for attempt := 0; attempt <= maxRetries; attempt++ {
		if err := c.limiter.Wait(ctx); err != nil {
			return fmt.Errorf("rate limiter: %w", err)
		}

		req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(reqBody))
		if err != nil {
			return fmt.Errorf("build request: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+c.token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		if c.userAgent != "" {
			req.Header.Set("User-Agent", c.userAgent)
		}

		resp, err := c.httpClient.Do(req)
		if err != nil {
			return fmt.Errorf("http: %w", err)
		}

		respBody, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()

		// Retry on 429 and 5xx.
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			if attempt == maxRetries {
				return parseAPIError(resp.StatusCode, respBody)
			}
			wait := c.backoff(attempt, resp.Header.Get("Retry-After"))
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
			}
			continue
		}

		// 404 is returned as an *APIError so the HubSpot body reaches the
		// diagnostic; it still satisfies errors.Is(err, ErrNotFound) via
		// APIError.Is, preserving the sentinel contract callers depend on.
		if resp.StatusCode >= 400 {
			return parseAPIError(resp.StatusCode, respBody)
		}
		if out != nil && len(respBody) > 0 {
			if err := json.Unmarshal(respBody, out); err != nil {
				return fmt.Errorf("decode response: %w", err)
			}
		}
		return nil
	}
	return fmt.Errorf("exhausted retries")
}

func defaultBackoff(attempt int, retryAfter string) time.Duration {
	if retryAfter != "" {
		if secs, err := strconv.Atoi(retryAfter); err == nil {
			return time.Duration(secs) * time.Second
		}
	}
	// Exponential: 1s, 2s, 4s, 8s, 16s
	return time.Duration(1<<attempt) * time.Second
}
