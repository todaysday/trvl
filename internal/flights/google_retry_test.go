package flights

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/batchexec"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/travelmcp"
)

func TestGoogleRoundTripRefusalStopsRequests(t *testing.T) {
	t.Setenv("TRVL_PREFETCH", "0")
	for _, tc := range []struct {
		name                string
		status              int
		body, reason, scope string
	}{
		{"blocked", 403, "blocked", models.ReasonBlocked, ""},
		{"outage", 503, "busy", models.ReasonUnavailable, "google_flights"},
		{"exhausted", 200, `[["wrb.fr",null,null,null,null,[8]]]`, models.ReasonRateLimited, "google_shared"},
		{"top level quota", 200, `{"error":{"status":"RESOURCE_EXHAUSTED"}}`, models.ReasonRateLimited, "google_shared"},
		{"declined", 200, `[["wrb.fr",null,null,null,null,[9]]]`, models.ReasonOther, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			date := time.Now().UTC().AddDate(0, 0, 40)
			opts := SearchOptions{Sources: []string{"google_flights"}, Adults: 2, Currency: "USD", NoHacks: true, ReturnDate: date.AddDate(0, 0, 3).Format(time.DateOnly)}
			result, err := SearchFlightsWithClient(t.Context(), batchexec.NewTestClient(srv.URL), "MNL", "CEB", date.Format(time.DateOnly), opts)
			if err == nil || result == nil || result.Success || len(result.ProviderStatuses) == 0 || hits.Load() != 1 {
				t.Fatalf("result %v err %v requests %d", result, err, hits.Load())
			}
			first := result.ProviderStatuses[0]
			if first.EffectiveReason() != tc.reason {
				t.Fatalf("wrong cause %+v", first)
			}
			for _, st := range result.ProviderStatuses {
				if !strings.HasSuffix(st.ID, ":google_flights") {
					continue
				}
				if tc.scope == "" {
					if st.FixHintCode != googleDeclinedCode || st.RetryAt != "" || st.RetryAfterSeconds != 0 {
						t.Fatalf("unexpected retry %+v", st)
					}
				} else if st.CooldownScope != tc.scope || st.RetryAt == "" || st.RetryAfterSeconds <= 0 || st.RetryAt != first.RetryAt || st.FixHint != "Retry Google Flights after "+st.RetryAt {
					t.Fatalf("wrong retry %+v", st)
				}
			}
		})
	}
}

func TestGoogleCalendar503DoesNotScan(t *testing.T) {
	assertCalendarDoesNotScan(t, 503, nil, "503")
}

func TestGoogleCalendarSourcesKeepRetryAndStoredHistory(t *testing.T) {
	batchexec.ResetCityCache()
	t.Cleanup(batchexec.ResetCityCache)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Retry-After", "75")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	client := batchexec.NewTestClient(srv.URL)
	opts := CalendarSourceOptions{CalendarOptions: CalendarOptions{FromDate: "2027-05-01", ToDate: "2027-05-03"}}
	out, err := searchCalendarSources(t.Context(), "MNL", "CEB", opts, calendarSourceCalls{
		priceWinEnabled: true,
		live: func(ctx context.Context, origin, destination string, opts CalendarOptions) (*models.DateSearchResult, error) {
			return searchCalendarWithClient(ctx, client, origin, destination, opts, nil)
		},
		stored: func(context.Context, travelmcp.FlightCalendarRequest) ([]travelmcp.StoredFlightPrice, models.ProviderStatus) {
			return []travelmcp.StoredFlightPrice{{Date: "2027-05-02", Price: 30}}, models.ProviderStatus{ID: "pricewin", Status: models.StatusOK, Results: 1}
		},
	})
	if err != nil || !out.Success || out.Count != 0 || out.StoredCount != 1 || len(out.ProviderStatuses) != 2 || hits.Load() != 1 {
		t.Fatalf("calendar result %+v, err=%v requests=%d", out, err, hits.Load())
	}
	st := out.ProviderStatuses[0]
	if st.EffectiveReason() != models.ReasonRateLimited || st.FixHintCode != googleCooldownCode || st.RetryAt == "" || st.RetryAfterSeconds <= 0 || st.CooldownScope != "google_shared" {
		t.Fatalf("missing calendar retry status %+v", st)
	}
}
