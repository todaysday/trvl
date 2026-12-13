package batchexec

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestGoogleRetrySignalsAndScope(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     int
		body, hint string
		seconds    int
		scope      string
	}{
		{"temporary outage", 503, "busy", "", 60, "google_flights"},
		{"hinted outage", 503, "", "95", 95, "google_shared"},
		{"hinted block", 403, "", "70", 70, "google_shared"},
		{"bare internal", 200, wrbCode13, "", 900, "google_flights"},
		{"rpc exhausted after decline", 200, `[["wrb.fr",null,null,null,null,[9]],["wrb.fr",null,null,null,null,[8]]]`, "", 900, "google_shared"},
		{"structured top level", 200, `{"error":{"status":"RESOURCE_EXHAUSTED","details":[{"retryDelay":"42.5s"}]}}`, "", 43, "google_shared"},
		{"structured retry seconds", 200, `[["wrb.fr",null,"{\"error\":{\"code\":429,\"details\":[{\"retryAfterSeconds\":\"54\"}]}}"]]`, "", 54, "google_shared"},
		{"header overrides body", 429, `{"error":{"details":[{"retryDelay":"87s"}]}}`, "75", 75, "google_shared"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if hits.Add(1) != 1 {
					w.WriteHeader(200)
					return
				}
				w.Header().Set("Retry-After", tc.hint)
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			c := NewTestClient(srv.URL)
			status, _, err := c.PostForm(t.Context(), FlightsURL, "request")
			if err != nil || status != tc.status {
				t.Fatalf("first response %v %v", status, err)
			}
			at, secs, scope := c.GoogleRetryInfo("google_flights")
			deadline, err := time.Parse(time.RFC3339, at)
			if err != nil || secs < tc.seconds-1 || secs > tc.seconds || scope != tc.scope || deadline.Before(c.GoogleFlightsCooldownUntil()) {
				t.Fatalf("invalid retry clock %q delay %d scope %q err=%v", at, secs, scope, err)
			}
			if _, _, err := c.PostForm(t.Context(), FlightsURL, "another"); !errors.Is(err, ErrRefused) || hits.Load() != 1 {
				t.Fatalf("retried during pause %v hits=%d", err, hits.Load())
			}
			_, _, err = c.PostForm(t.Context(), HotelsURL, "hotel")
			if tc.scope == "google_shared" {
				if !errors.Is(err, ErrRefused) || hits.Load() != 1 {
					t.Fatalf("shared pause missed %v hits=%d", err, hits.Load())
				}
			} else if err != nil || hits.Load() != 2 {
				t.Fatalf("local pause affected hotels %v hits=%d", err, hits.Load())
			}
		})
	}
}

func TestGoogleRetryDoesNotTreatInventoryAsQuota(t *testing.T) {
	for _, body := range []string{
		`[["wrb.fr",null,"[8,13,429,\"RESOURCE_EXHAUSTED\"]",null,null,null]]`,
		`{"status":"RESOURCE_EXHAUSTED","code":429}`,
		`[["wrb.fr",null,null,null,null,[9]]]`,
	} {
		if _, wait := googlePause(googleFlights, 200, "", []byte(body), time.Now()); wait != 0 {
			t.Fatalf("spurious pause for %q", body)
		}
	}
}
