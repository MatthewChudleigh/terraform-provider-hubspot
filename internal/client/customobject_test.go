package client

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/time/rate"
)

// purgeServer answers the hard-delete DELETE with 204 and lets the schema go on
// resolving for `resolvesFor` further GETs - HubSpot's asynchronous hard delete,
// which is what makes a single-shot read-back call a success a failure.
func purgeServer(t *testing.T, resolvesFor int) (*httptest.Server, *int, *int) {
	t.Helper()
	gets, deletes := 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodDelete {
			deletes++
			w.WriteHeader(http.StatusNoContent)
			return
		}
		gets++
		if gets <= resolvesFor {
			_, _ = fmt.Fprint(w, `{"name":"project","objectTypeId":"2-1"}`)
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = fmt.Fprint(w, `{"message":"not found"}`)
	}))
	t.Cleanup(srv.Close)
	return srv, &gets, &deletes
}

func purgeTestClient(srv *httptest.Server, delays []time.Duration) *Client {
	return New(Config{
		AccessToken:       "tok",
		BaseURL:           srv.URL,
		Limiter:           rate.NewLimiter(rate.Inf, 0),
		Backoff:           func(int, string) time.Duration { return 0 },
		PurgeVerifyDelays: delays,
	})
}

// The purge that prompted this: HubSpot answered 204, the schema still resolved
// on the GET immediately after, and it had genuinely gone by the time the
// operator looked again. Polling the read-back is what turns that into the
// success it was.
func TestPurgeCustomObjectSchema_WaitsOutAnAsynchronousDelete(t *testing.T) {
	srv, gets, _ := purgeServer(t, 2)
	c := purgeTestClient(srv, []time.Duration{0, 0, 0, 0})

	if err := c.PurgeCustomObjectSchema(context.Background(), "2-1"); err != nil {
		t.Fatalf("purge should succeed once the schema stops resolving: %v", err)
	}
	if *gets != 3 {
		t.Errorf("expected 3 read-backs (2 still resolving, 1 gone), got %d", *gets)
	}
}

// A schema that survives the whole schedule is still reported as a failure: it
// goes on reserving its name, and the caller cannot create over it.
func TestPurgeCustomObjectSchema_SurvivingTheScheduleIsAFailure(t *testing.T) {
	srv, gets, _ := purgeServer(t, 1000)
	c := purgeTestClient(srv, []time.Duration{0, 0, 0})

	err := c.PurgeCustomObjectSchema(context.Background(), "2-1")
	if err == nil {
		t.Fatal("expected an error when the schema outlives its own purge")
	}
	if !strings.Contains(err.Error(), "still resolves") {
		t.Errorf("error should say the schema still resolves, got %q", err)
	}
	if *gets != 3 {
		t.Errorf("expected the full 3-step schedule to be polled, got %d read-backs", *gets)
	}
}

// An empty schedule must not be read as "skip the read-back" - that is exactly
// the check whose absence let a purge that never happened report success.
func TestPurgeCustomObjectSchema_EmptyScheduleStillVerifies(t *testing.T) {
	srv, gets, _ := purgeServer(t, 0)
	c := purgeTestClient(srv, nil)

	if err := c.PurgeCustomObjectSchema(context.Background(), "2-1"); err != nil {
		t.Fatalf("purge: %v", err)
	}
	if *gets == 0 {
		t.Error("a nil schedule must still verify the purge, not skip the read-back")
	}
}

// A 404 from the DELETE itself means the schema is already gone, which is all
// the caller wanted - and there is nothing left to read back.
func TestPurgeCustomObjectSchema_AlreadyGoneNeedsNoReadBack(t *testing.T) {
	gets := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodDelete {
			gets++
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = fmt.Fprint(w, `{"message":"not found"}`)
	}))
	t.Cleanup(srv.Close)

	if err := purgeTestClient(srv, []time.Duration{0}).PurgeCustomObjectSchema(context.Background(), "2-1"); err != nil {
		t.Fatalf("a 404 on the purge is success, got %v", err)
	}
	if gets != 0 {
		t.Errorf("expected no read-back after a 404 purge, got %d", gets)
	}
}
