package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// ErrNotFound is the sentinel callers match with errors.Is to treat a response
// as "resource gone" for refresh/adopt purposes. A 404 is returned as an
// *APIError (which carries HubSpot's real message) whose Is method reports true
// for this sentinel; the bare value is still used where no response body exists.
var ErrNotFound = errors.New("hubspot: not found")

// APIError represents a non-2xx response from HubSpot.
type APIError struct {
	StatusCode  int
	Message     string  `json:"message"`
	Category    string  `json:"category"`
	SubCategory string  `json:"subCategory"`
	Errors      []Issue `json:"errors,omitempty"`
	Raw         string
}

// Issue is one of potentially many error entries in an APIError.
type Issue struct {
	Message string `json:"message"`
	In      string `json:"in,omitempty"`
	Code    string `json:"code,omitempty"`
}

func (e *APIError) Error() string {
	msg := e.Message
	if msg == "" {
		msg = e.Raw
	}
	out := fmt.Sprintf("hubspot api %d: %s", e.StatusCode, msg)

	// HubSpot's top-level message is often generic (e.g. schema-create returns
	// "There was a problem with the request."); the actionable detail lives in
	// the errors[] array. Append each issue so the real reason reaches the
	// terraform diagnostic instead of being swallowed.
	for _, iss := range e.Errors {
		if iss.Message == "" {
			continue
		}
		detail := iss.Message
		if iss.In != "" {
			detail += fmt.Sprintf(" (in: %s)", iss.In)
		}
		if iss.Code != "" {
			detail += fmt.Sprintf(" [%s]", iss.Code)
		}
		out += "\n  - " + detail
	}
	return out
}

// Is lets a 404 *APIError satisfy errors.Is(err, ErrNotFound) while still
// carrying HubSpot's real response body/message. This keeps the sentinel
// contract callers rely on (refresh/adopt logic) without discarding the detail
// (e.g. "cannot find properties [lead_score] of type ObjectTypeId{...}")
// that makes a 404 diagnosable.
func (e *APIError) Is(target error) bool {
	return target == ErrNotFound && e.StatusCode == http.StatusNotFound
}

// IsNotFound reports whether err is (or wraps) a 404 — either the ErrNotFound
// sentinel or an *APIError with StatusCode 404.
func IsNotFound(err error) bool {
	return errors.Is(err, ErrNotFound)
}

// IsInvalidObjectType reports whether err is HubSpot's response for a custom
// object type that doesn't exist (typically purged): a 400 whose message is
// "Invalid object or event type id: <id>" / "Unable to infer object type from:
// <id>". HubSpot returns 400 here rather than 404, so callers that want a
// purged schema to read as "gone" (and self-heal stale state) must check this
// in addition to IsNotFound.
func IsInvalidObjectType(err error) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	if apiErr.StatusCode != http.StatusBadRequest {
		return false
	}
	msg := strings.ToLower(apiErr.Message)
	return strings.Contains(msg, "invalid object or event type id") ||
		strings.Contains(msg, "unable to infer object type from")
}

// IsConflict reports whether err represents an "already exists" conflict from
// HubSpot. Two shapes occur in practice:
//
//   - a 409 Conflict (properties / property groups re-created under a reserved
//     name), and
//   - a 400 Bad Request whose message contains "already exists" (pipeline
//     stages return this rather than a 409).
//
// Resources use this to implement adopt-on-create: when a create collides with
// a resource that already exists server-side (typically an orphan left by a
// partially-applied run that never persisted to state), the resource looks the
// existing object up by its natural key and brings it under management instead
// of failing the apply.
func IsConflict(err error) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	if apiErr.StatusCode == http.StatusConflict {
		return true
	}
	if apiErr.StatusCode == http.StatusBadRequest &&
		strings.Contains(strings.ToLower(apiErr.Message), "already exists") {
		return true
	}
	return false
}

func parseAPIError(status int, body []byte) error {
	var e APIError
	e.StatusCode = status
	e.Raw = string(body)
	_ = json.Unmarshal(body, &e)
	return &e
}
