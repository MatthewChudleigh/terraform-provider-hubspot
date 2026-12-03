package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/time/rate"
)

// recordedRequest captures what the server saw for a single call.
type recordedRequest struct {
	Method string
	Path   string
	Header http.Header
	Body   []byte
}

// scriptedResponse is one server reply.
type scriptedResponse struct {
	Status  int
	Headers map[string]string
	Body    string
}

// scriptedHandler returns responses in order. The Nth call (0-indexed) gets
// responses[N]; if N >= len(responses) the last entry is reused.
func scriptedHandler(t *testing.T, recorded *[]recordedRequest, responses []scriptedResponse) http.HandlerFunc {
	t.Helper()
	var n int32
	return func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = r.Body.Close()
		*recorded = append(*recorded, recordedRequest{
			Method: r.Method,
			Path:   r.URL.Path,
			Header: r.Header.Clone(),
			Body:   body,
		})
		i := int(atomic.AddInt32(&n, 1)) - 1
		if i >= len(responses) {
			i = len(responses) - 1
		}
		resp := responses[i]
		for k, v := range resp.Headers {
			w.Header().Set(k, v)
		}
		w.WriteHeader(resp.Status)
		_, _ = io.WriteString(w, resp.Body)
	}
}

// testClient wires a Client to srv with fast, deterministic retry/limiter.
func testClient(t *testing.T, srv *httptest.Server) (*Client, *[]recordedRequest) {
	t.Helper()
	rec := &[]recordedRequest{}
	return newTestClientWithHandler(t, srv, rec), rec
}

func newTestClientWithHandler(t *testing.T, srv *httptest.Server, _ *[]recordedRequest) *Client {
	t.Helper()
	return New(Config{
		AccessToken: "tok",
		BaseURL:     srv.URL,
		UserAgent:   "test-agent/1.0",
		Limiter:     rate.NewLimiter(rate.Inf, 0),
		Backoff:     func(attempt int, ra string) time.Duration { return 0 },
	})
}

// newServer builds an httptest.Server whose handler is built from rec+responses.
func newServer(t *testing.T, responses []scriptedResponse) (*httptest.Server, *[]recordedRequest) {
	t.Helper()
	rec := &[]recordedRequest{}
	srv := httptest.NewServer(scriptedHandler(t, rec, responses))
	t.Cleanup(srv.Close)
	return srv, rec
}

// -- request shape --------------------------------------------------------

func TestDo_SetsHeadersAndMarshalsBody(t *testing.T) {
	srv, rec := newServer(t, []scriptedResponse{
		{Status: 200, Body: `{"ok":true}`},
	})
	c := New(Config{
		AccessToken: "secret",
		BaseURL:     srv.URL,
		UserAgent:   "ua/9",
		Limiter:     rate.NewLimiter(rate.Inf, 0),
		Backoff:     func(int, string) time.Duration { return 0 },
	})

	in := map[string]string{"name": "n"}
	var out map[string]bool
	if err := c.Do(context.Background(), "POST", "/x", in, &out); err != nil {
		t.Fatalf("unexpected: %v", err)
	}

	if len(*rec) != 1 {
		t.Fatalf("want 1 call, got %d", len(*rec))
	}
	r := (*rec)[0]
	if r.Method != "POST" || r.Path != "/x" {
		t.Errorf("method/path: %s %s", r.Method, r.Path)
	}
	if got := r.Header.Get("Authorization"); got != "Bearer secret" {
		t.Errorf("auth header: %q", got)
	}
	if got := r.Header.Get("Content-Type"); got != "application/json" {
		t.Errorf("content-type: %q", got)
	}
	if got := r.Header.Get("Accept"); got != "application/json" {
		t.Errorf("accept: %q", got)
	}
	if got := r.Header.Get("User-Agent"); got != "ua/9" {
		t.Errorf("ua: %q", got)
	}
	if string(r.Body) != `{"name":"n"}` {
		t.Errorf("body: %s", r.Body)
	}
	if !out["ok"] {
		t.Errorf("decoded out: %+v", out)
	}
}

func TestDo_OmitsUserAgentWhenEmpty(t *testing.T) {
	srv, rec := newServer(t, []scriptedResponse{{Status: 204}})
	c := New(Config{
		AccessToken: "t",
		BaseURL:     srv.URL,
		Limiter:     rate.NewLimiter(rate.Inf, 0),
		Backoff:     func(int, string) time.Duration { return 0 },
	})
	if err := c.Do(context.Background(), "GET", "/y", nil, nil); err != nil {
		t.Fatal(err)
	}
	// Go's http stack sets a default UA if we don't. We assert we didn't
	// explicitly set our own - the default is "Go-http-client/1.1".
	got := (*rec)[0].Header.Get("User-Agent")
	if got != "" && !strings.HasPrefix(got, "Go-http-client") {
		t.Errorf("unexpected UA: %q", got)
	}
}

func TestDo_NilBodySendsEmpty(t *testing.T) {
	srv, rec := newServer(t, []scriptedResponse{{Status: 200, Body: `{}`}})
	c, _ := testClient(t, srv)
	if err := c.Do(context.Background(), "GET", "/z", nil, nil); err != nil {
		t.Fatal(err)
	}
	if len((*rec)[0].Body) != 0 {
		t.Errorf("expected empty body, got %q", (*rec)[0].Body)
	}
}

func TestDo_NilOutIgnoresResponseBody(t *testing.T) {
	srv, _ := newServer(t, []scriptedResponse{{Status: 200, Body: `{"any":"thing"}`}})
	c, _ := testClient(t, srv)
	if err := c.Do(context.Background(), "GET", "/z", nil, nil); err != nil {
		t.Fatalf("unexpected: %v", err)
	}
}

func TestDo_EmptyBodyWithNonNilOutIsOK(t *testing.T) {
	srv, _ := newServer(t, []scriptedResponse{{Status: 200, Body: ""}})
	c, _ := testClient(t, srv)
	var out map[string]any
	if err := c.Do(context.Background(), "GET", "/z", nil, &out); err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if out != nil {
		t.Errorf("expected out unset, got %v", out)
	}
}

func TestDo_MarshalErrorOnUnsupportedBody(t *testing.T) {
	srv, _ := newServer(t, []scriptedResponse{{Status: 200}})
	c, _ := testClient(t, srv)
	ch := make(chan int)
	err := c.Do(context.Background(), "POST", "/x", ch, nil)
	if err == nil || !strings.Contains(err.Error(), "marshal request body") {
		t.Fatalf("want marshal error, got %v", err)
	}
}

func TestDo_DecodeErrorOnBadJSON(t *testing.T) {
	srv, _ := newServer(t, []scriptedResponse{{Status: 200, Body: `not json`}})
	c, _ := testClient(t, srv)
	var out map[string]any
	err := c.Do(context.Background(), "GET", "/x", nil, &out)
	if err == nil || !strings.Contains(err.Error(), "decode response") {
		t.Fatalf("want decode error, got %v", err)
	}
}

// -- status handling ------------------------------------------------------

func TestDo_404IsErrNotFound(t *testing.T) {
	srv, _ := newServer(t, []scriptedResponse{{Status: 404, Body: `{"message":"nope"}`}})
	c, _ := testClient(t, srv)
	err := c.Do(context.Background(), "GET", "/x", nil, nil)
	if !IsNotFound(err) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("errors.Is should hold")
	}
}

// A 404 must still satisfy the ErrNotFound sentinel contract while also
// surfacing HubSpot's real message and errors[] detail (previously the body was
// discarded, leaving only the opaque "hubspot: not found").
func TestDo_404SurfacesBodyAndSentinel(t *testing.T) {
	body := `{"message":"cannot find properties [avg_order_value, min_order] of type ObjectTypeId{...}","category":"OBJECT_NOT_FOUND","errors":[{"message":"unknown property avg_order_value","in":"avg_order_value"}]}`
	srv, _ := newServer(t, []scriptedResponse{{Status: 404, Body: body}})
	c, _ := testClient(t, srv)

	err := c.Do(context.Background(), "POST", "/x", nil, nil)

	// Sentinel contract preserved.
	if !IsNotFound(err) {
		t.Fatalf("want IsNotFound, got %v", err)
	}
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("errors.Is(err, ErrNotFound) should hold")
	}

	// But the concrete *APIError carries the diagnosable detail.
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("want *APIError, got %T: %v", err, err)
	}
	if apiErr.StatusCode != http.StatusNotFound {
		t.Errorf("StatusCode=%d, want 404", apiErr.StatusCode)
	}
	if !strings.Contains(err.Error(), "avg_order_value") {
		t.Errorf("Error() must include HubSpot body: %s", err.Error())
	}
	if !strings.Contains(err.Error(), "unknown property avg_order_value") {
		t.Errorf("Error() must include errors[] detail: %s", err.Error())
	}

	// A 404 is not a conflict.
	if IsConflict(err) {
		t.Errorf("404 must not be treated as a conflict")
	}
}

// A non-JSON 404 body (no structured message) still round-trips as a
// not-found sentinel and preserves the raw body.
func TestDo_404NonJSONBodyIsNotFound(t *testing.T) {
	srv, _ := newServer(t, []scriptedResponse{{Status: 404, Body: `Not Found`}})
	c, _ := testClient(t, srv)
	err := c.Do(context.Background(), "GET", "/x", nil, nil)
	if !IsNotFound(err) {
		t.Fatalf("want IsNotFound, got %v", err)
	}
	if !strings.Contains(err.Error(), "Not Found") {
		t.Errorf("Error() should fall back to raw body: %s", err.Error())
	}
}

func TestDo_4xxStructuredBodyParsesAPIError(t *testing.T) {
	body := `{"message":"bad","category":"VALIDATION_ERROR","errors":[{"message":"x is required","in":"x","code":"REQUIRED"}]}`
	srv, _ := newServer(t, []scriptedResponse{{Status: 400, Body: body}})
	c, _ := testClient(t, srv)

	err := c.Do(context.Background(), "POST", "/x", nil, nil)
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("want *APIError, got %T: %v", err, err)
	}
	if apiErr.StatusCode != 400 || apiErr.Message != "bad" || apiErr.Category != "VALIDATION_ERROR" {
		t.Errorf("fields: %+v", apiErr)
	}
	if len(apiErr.Errors) != 1 || apiErr.Errors[0].Code != "REQUIRED" || apiErr.Errors[0].In != "x" {
		t.Errorf("issues: %+v", apiErr.Errors)
	}
	if !strings.Contains(apiErr.Error(), "400") || !strings.Contains(apiErr.Error(), "bad") {
		t.Errorf("Error(): %s", apiErr.Error())
	}
}

func TestDo_4xxNonJSONBodyKeepsRaw(t *testing.T) {
	srv, _ := newServer(t, []scriptedResponse{{Status: 403, Body: `forbidden, not json`}})
	c, _ := testClient(t, srv)
	err := c.Do(context.Background(), "GET", "/x", nil, nil)
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("want *APIError, got %v", err)
	}
	if apiErr.Message != "" {
		t.Errorf("expected empty Message, got %q", apiErr.Message)
	}
	if apiErr.Raw != "forbidden, not json" {
		t.Errorf("raw: %q", apiErr.Raw)
	}
	if !strings.Contains(apiErr.Error(), "forbidden, not json") {
		t.Errorf("Error() should fall back to Raw: %s", apiErr.Error())
	}
}

// HubSpot's top-level message is often generic; Error() must append the
// errors[] detail so the real reason reaches the terraform diagnostic.
func TestAPIError_SurfacesIssueDetail(t *testing.T) {
	e := &APIError{
		StatusCode: 400,
		Message:    "There was a problem with the request.",
		Errors: []Issue{
			{Message: "groupName cannot be empty", In: "properties[0].groupName", Code: "INVALID_INPUT"},
			{Message: "primaryDisplayProperty is required", Code: "REQUIRED"},
		},
	}
	got := e.Error()
	for _, want := range []string{
		"400", "There was a problem with the request.",
		"groupName cannot be empty", "in: properties[0].groupName", "INVALID_INPUT",
		"primaryDisplayProperty is required", "REQUIRED",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("Error() missing %q:\n%s", want, got)
		}
	}
}

func TestIsInvalidObjectType(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"purged id 400", &APIError{StatusCode: http.StatusBadRequest, Message: "Invalid object or event type id: 2-1000006"}, true},
		{"infer 400", &APIError{StatusCode: http.StatusBadRequest, Message: "Unable to infer object type from: licensee"}, true},
		{"wrapped", fmt.Errorf("read: %w", &APIError{StatusCode: http.StatusBadRequest, Message: "Invalid object or event type id: x"}), true},
		{"other 400", &APIError{StatusCode: http.StatusBadRequest, Message: "probability cannot be null"}, false},
		{"404", &APIError{StatusCode: http.StatusNotFound, Message: "not found"}, false},
		{"not api error", errors.New("boom"), false},
	}
	for _, c := range cases {
		if got := IsInvalidObjectType(c.err); got != c.want {
			t.Errorf("%s: IsInvalidObjectType()=%v want %v", c.name, got, c.want)
		}
	}
}

// Regression: an empty GroupName must be omitted from the create payload.
// HubSpot's schema-create rejects "groupName":"" with a generic 400; the
// custom-object seed properties intentionally leave the group null.
func TestPropertyCreate_OmitsEmptyGroupName(t *testing.T) {
	b, err := json.Marshal(PropertyCreate{Name: "licensee_name", Label: "Licensee Name", Type: "string", FieldType: "text"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "groupName") {
		t.Errorf("empty GroupName should be omitted, got: %s", b)
	}

	b, err = json.Marshal(PropertyCreate{Name: "x", Label: "X", Type: "string", FieldType: "text", GroupName: "service_identity"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"groupName":"service_identity"`) {
		t.Errorf("non-empty GroupName should be present, got: %s", b)
	}
}

// -- retry / backoff ------------------------------------------------------

func TestDo_RetriesOn429ThenSucceeds(t *testing.T) {
	srv, rec := newServer(t, []scriptedResponse{
		{Status: 429, Headers: map[string]string{"Retry-After": "2"}, Body: `{"message":"slow down"}`},
		{Status: 200, Body: `{"ok":true}`},
	})

	var sawRetryAfter string
	c := New(Config{
		AccessToken: "t",
		BaseURL:     srv.URL,
		Limiter:     rate.NewLimiter(rate.Inf, 0),
		Backoff: func(attempt int, ra string) time.Duration {
			sawRetryAfter = ra
			return 0
		},
	})

	var out map[string]bool
	if err := c.Do(context.Background(), "GET", "/x", nil, &out); err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if len(*rec) != 2 {
		t.Fatalf("want 2 calls, got %d", len(*rec))
	}
	if sawRetryAfter != "2" {
		t.Errorf("backoff did not receive Retry-After header, got %q", sawRetryAfter)
	}
	if !out["ok"] {
		t.Errorf("out: %+v", out)
	}
}

func TestDo_RetriesOn5xxThenSucceeds(t *testing.T) {
	srv, rec := newServer(t, []scriptedResponse{
		{Status: 502, Body: `bad gateway`},
		{Status: 503, Body: `unavailable`},
		{Status: 200, Body: `{}`},
	})
	c, _ := testClient(t, srv)
	if err := c.Do(context.Background(), "GET", "/x", nil, nil); err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if len(*rec) != 3 {
		t.Fatalf("want 3 calls, got %d", len(*rec))
	}
}

func TestDo_RetryExhaustionReturnsParsedAPIError(t *testing.T) {
	// maxRetries=5 → 6 total attempts. Script enough 429s to exhaust.
	responses := make([]scriptedResponse, 0, 6)
	for i := 0; i < 6; i++ {
		responses = append(responses, scriptedResponse{
			Status: 429,
			Body:   `{"message":"rate limited","category":"RATE_LIMIT"}`,
		})
	}
	srv, rec := newServer(t, responses)
	c, _ := testClient(t, srv)

	err := c.Do(context.Background(), "GET", "/x", nil, nil)
	if len(*rec) != 6 {
		t.Errorf("want 6 attempts, got %d", len(*rec))
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("want *APIError on exhaustion, got %T: %v", err, err)
	}
	if apiErr.StatusCode != 429 || apiErr.Category != "RATE_LIMIT" {
		t.Errorf("fields: %+v", apiErr)
	}
}

func TestDo_ContextCancelledDuringBackoff(t *testing.T) {
	srv, _ := newServer(t, []scriptedResponse{
		{Status: 429, Body: `{}`},
		{Status: 200, Body: `{}`},
	})
	ctx, cancel := context.WithCancel(context.Background())
	c := New(Config{
		AccessToken: "t",
		BaseURL:     srv.URL,
		Limiter:     rate.NewLimiter(rate.Inf, 0),
		Backoff: func(attempt int, ra string) time.Duration {
			cancel()
			return 5 * time.Second
		},
	})
	err := c.Do(ctx, "GET", "/x", nil, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
}

func TestDo_ContextCancelledBeforeLimiterWait(t *testing.T) {
	srv, _ := newServer(t, []scriptedResponse{{Status: 200, Body: `{}`}})
	// Limiter with no burst and finite rate → Wait blocks until ctx canceled.
	c := New(Config{
		AccessToken: "t",
		BaseURL:     srv.URL,
		Limiter:     rate.NewLimiter(rate.Every(time.Hour), 0),
		Backoff:     func(int, string) time.Duration { return 0 },
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := c.Do(ctx, "GET", "/x", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "rate limiter") {
		t.Fatalf("want wrapped rate limiter error, got %v", err)
	}
}

func TestDo_TransportErrorIsNotRetried(t *testing.T) {
	// Pin current behavior: connection-level error returns immediately.
	srv, _ := newServer(t, []scriptedResponse{{Status: 200, Body: `{}`}})
	srv.Close() // force immediate failure
	c := New(Config{
		AccessToken: "t",
		BaseURL:     srv.URL,
		Limiter:     rate.NewLimiter(rate.Inf, 0),
		Backoff:     func(int, string) time.Duration { return 0 },
	})
	err := c.Do(context.Background(), "GET", "/x", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "http:") {
		t.Fatalf("want wrapped http error, got %v", err)
	}
}

// -- defaultBackoff -------------------------------------------------------

func TestDefaultBackoff(t *testing.T) {
	cases := []struct {
		name       string
		attempt    int
		retryAfter string
		want       time.Duration
	}{
		{"retry-after numeric", 0, "3", 3 * time.Second},
		{"retry-after garbage falls back", 2, "soon", 4 * time.Second},
		{"exponential attempt 0", 0, "", 1 * time.Second},
		{"exponential attempt 3", 3, "", 8 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := defaultBackoff(tc.attempt, tc.retryAfter); got != tc.want {
				t.Errorf("got %s want %s", got, tc.want)
			}
		})
	}
}

// -- PropertyGroup wrappers ----------------------------------------------

func TestCreatePropertyGroup_PathAndBody(t *testing.T) {
	srv, rec := newServer(t, []scriptedResponse{
		{Status: 201, Body: `{"name":"g","label":"G","displayOrder":2}`},
	})
	c, _ := testClient(t, srv)

	got, err := c.CreatePropertyGroup(context.Background(), "2-1234567", PropertyGroupCreate{
		Name: "g", Label: "G", DisplayOrder: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "g" || got.DisplayOrder != 2 {
		t.Errorf("response: %+v", got)
	}
	r := (*rec)[0]
	if r.Method != "POST" {
		t.Errorf("method: %s", r.Method)
	}
	if r.Path != "/crm/properties/2026-03/2-1234567/groups" {
		t.Errorf("path: %s", r.Path)
	}
	var sent map[string]any
	if err := json.Unmarshal(r.Body, &sent); err != nil {
		t.Fatal(err)
	}
	if sent["name"] != "g" || sent["label"] != "G" {
		t.Errorf("body: %v", sent)
	}
	if _, ok := sent["archived"]; ok {
		t.Errorf("create payload should not include archived")
	}
}

func TestGetPropertyGroup_EscapesPath(t *testing.T) {
	srv, rec := newServer(t, []scriptedResponse{
		{Status: 200, Body: `{"name":"weird name","label":"L","displayOrder":0}`},
	})
	c, _ := testClient(t, srv)
	if _, err := c.GetPropertyGroup(context.Background(), "contacts", "weird name"); err != nil {
		t.Fatal(err)
	}
	// PathEscape encodes spaces as %20; net/http decodes URL.Path back to literal.
	if got := (*rec)[0].Path; got != "/crm/properties/2026-03/contacts/groups/weird name" {
		t.Errorf("path: %s", got)
	}
}

func TestUpdatePropertyGroup_AllNilProducesEmptyObject(t *testing.T) {
	srv, rec := newServer(t, []scriptedResponse{
		{Status: 200, Body: `{"name":"g","label":"L","displayOrder":0}`},
	})
	c, _ := testClient(t, srv)
	if _, err := c.UpdatePropertyGroup(context.Background(), "contacts", "g", PropertyGroupUpdate{}); err != nil {
		t.Fatal(err)
	}
	if string((*rec)[0].Body) != `{}` {
		t.Errorf("expected empty object body, got %q", (*rec)[0].Body)
	}
}

func TestUpdatePropertyGroup_OnlySetFieldsSent(t *testing.T) {
	srv, rec := newServer(t, []scriptedResponse{
		{Status: 200, Body: `{"name":"g","label":"NEW","displayOrder":0}`},
	})
	c, _ := testClient(t, srv)
	label := "NEW"
	if _, err := c.UpdatePropertyGroup(context.Background(), "contacts", "g", PropertyGroupUpdate{Label: &label}); err != nil {
		t.Fatal(err)
	}
	var sent map[string]any
	if err := json.Unmarshal((*rec)[0].Body, &sent); err != nil {
		t.Fatal(err)
	}
	if sent["label"] != "NEW" {
		t.Errorf("label: %v", sent["label"])
	}
	if _, ok := sent["displayOrder"]; ok {
		t.Errorf("displayOrder should be omitted when nil, body: %v", sent)
	}
}

func TestDeletePropertyGroup_404IsErrNotFound(t *testing.T) {
	srv, _ := newServer(t, []scriptedResponse{{Status: 404, Body: `{}`}})
	c, _ := testClient(t, srv)
	err := c.DeletePropertyGroup(context.Background(), "contacts", "missing")
	if !IsNotFound(err) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

// TestGetProperty_TwoStepLookup pins HubSpot's actual filter semantics for
// the single-property GET: `archived=true` returns ONLY archived properties,
// not "include archived". A previous version of this client appended
// `?archived=true` unconditionally and silently 404'd every live property,
// which made the Terraform provider treat freshly-created properties as
// gone and try to re-create them on every apply.
//
// The fix is to GET without the filter first (live bucket), then fall back
// to `?archived=true` only if the first call returns 404.
func TestGetProperty_TwoStepLookup(t *testing.T) {
	t.Run("live property: single call, no archived query", func(t *testing.T) {
		var calls int
		var queries []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			queries = append(queries, r.URL.RawQuery)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"name":"lead_score","label":"X","type":"number","fieldType":"number","groupName":"g","displayOrder":-1,"archived":false}`))
		}))
		t.Cleanup(srv.Close)
		c, _ := testClient(t, srv)

		p, err := c.GetProperty(context.Background(), "contacts", "lead_score")
		if err != nil {
			t.Fatalf("GetProperty: %v", err)
		}
		if p.Archived {
			t.Errorf("want archived=false")
		}
		if calls != 1 {
			t.Errorf("want exactly 1 HTTP call (live lookup), got %d (queries=%v)", calls, queries)
		}
		if queries[0] != "" {
			t.Errorf("first call must not carry ?archived=...; got %q", queries[0])
		}
	})

	t.Run("archived property: live 404 then archived hit", func(t *testing.T) {
		var queries []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			queries = append(queries, r.URL.RawQuery)
			// Emulate HubSpot: live (no query) returns 404, archived=true
			// returns the archived record.
			if r.URL.Query().Get("archived") == "true" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"name":"old_field","label":"X","type":"string","fieldType":"text","groupName":"g","displayOrder":-1,"archived":true}`))
				return
			}
			http.Error(w, `{"message":"not found"}`, http.StatusNotFound)
		}))
		t.Cleanup(srv.Close)
		c, _ := testClient(t, srv)

		p, err := c.GetProperty(context.Background(), "contacts", "old_field")
		if err != nil {
			t.Fatalf("GetProperty: %v", err)
		}
		if !p.Archived {
			t.Errorf("want archived=true")
		}
		if len(queries) != 2 {
			t.Fatalf("want 2 HTTP calls (live + archived); got %d (queries=%v)", len(queries), queries)
		}
		if queries[0] != "" || queries[1] != "archived=true" {
			t.Errorf("queries=%v want [%q, %q]", queries, "", "archived=true")
		}
	})

	t.Run("truly missing: both calls 404, returns ErrNotFound", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, `{"message":"not found"}`, http.StatusNotFound)
		}))
		t.Cleanup(srv.Close)
		c, _ := testClient(t, srv)

		_, err := c.GetProperty(context.Background(), "contacts", "never_existed")
		if !IsNotFound(err) {
			t.Errorf("want ErrNotFound, got %v", err)
		}
	})
}

func TestIsNotFound(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"sentinel", ErrNotFound, true},
		{"apierror 404", &APIError{StatusCode: http.StatusNotFound, Message: "cannot find properties [x]"}, true},
		{"wrapped apierror 404", fmt.Errorf("create: %w", &APIError{StatusCode: http.StatusNotFound}), true},
		{"apierror 400", &APIError{StatusCode: http.StatusBadRequest, Message: "not found"}, false},
		{"apierror 409", &APIError{StatusCode: http.StatusConflict}, false},
		{"nil", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsNotFound(tc.err); got != tc.want {
				t.Errorf("IsNotFound(%v)=%v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestIsConflict(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"409", &APIError{StatusCode: http.StatusConflict, Message: "Property already exists"}, true},
		{"400 already exists", &APIError{StatusCode: http.StatusBadRequest, Message: "Stage with label Complete in pipeline 123 on portal 456 already exists"}, true},
		{"400 already exists mixed case", &APIError{StatusCode: http.StatusBadRequest, Message: "Resource Already Exists"}, true},
		{"400 other", &APIError{StatusCode: http.StatusBadRequest, Message: "probability cannot be null"}, false},
		{"403", &APIError{StatusCode: http.StatusForbidden, Message: "requires scope"}, false},
		{"not found sentinel", ErrNotFound, false},
		{"nil", nil, false},
		{"wrapped 409", fmt.Errorf("create: %w", &APIError{StatusCode: http.StatusConflict, Message: "x already exists"}), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsConflict(tc.err); got != tc.want {
				t.Errorf("IsConflict(%v)=%v, want %v", tc.err, got, tc.want)
			}
		})
	}
}
