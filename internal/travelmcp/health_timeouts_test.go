package travelmcp

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/batchexec"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/providers"
)

func TestProviderTimeoutBreakdownAdapterDeadline(t *testing.T) {
	for _, n := range []int{0, 53} {
		st := providerStatus("pricewin", n, fmt.Errorf("poll: %w", context.DeadlineExceeded))
		want := models.StatusTimeout
		if n > 0 {
			want = models.StatusPartial
		}
		if st.Status != want || st.Reason != models.ReasonTimeout {
			t.Fatalf("timeout cause was lost: %+v", st)
		}
		e, ok := sourceHealthEntry("pricewin", "flights", time.Second, &st)
		if !ok || e.Status != want || e.ErrorClass != models.StatusTimeout || e.Results != n {
			t.Fatalf("missing typed cause: %+v", e)
		}
	}
}

func TestProviderTimeoutBreakdownPriceWin(t *testing.T) {
	fixtureSource(t, "pricewin", map[string]func(map[string]any) any{
		"search_flights_live": func(map[string]any) any {
			flights := make([]any, 53)
			for i := range flights {
				flights[i] = map[string]any{"departure": map[string]any{"airport": "MNL"}, "arrival": map[string]any{"airport": "CEB"}, "price": 68 + i, "currency": "USD"}
			}
			return map[string]any{"sessionId": "session", "status": "completed", "totalOutbound": 54, "outboundFlights": flights}
		},
		"poll_flight_results": func(map[string]any) any {
			return map[string]any{"status": "timeout", "outboundFlights": []any{}}
		},
		"search_hotels_live": func(map[string]any) any {
			return map[string]any{"status": "completed", "agodaStatus": "timeout", "bookingStatus": "failed", "hotels": []any{}}
		},
	})
	rows, status := SearchFlights(t.Context(), "pricewin", FlightRequest{Origin: "MNL", Destination: "CEB", Date: "2027-04-05", Adults: 2})
	if len(rows) != 53 || status.Status != models.StatusPartial || status.Reason != models.ReasonTimeout {
		t.Fatalf("timeout should preserve the snapshot: %d, %+v", len(rows), status)
	}
	if _, status := SearchHotels(t.Context(), "pricewin", hotelRequest()); status.Status != models.StatusTimeout {
		t.Fatalf("supplier timeout was lost: %+v", status)
	}
	dir, err := providers.HealthLogDir()
	if err != nil {
		t.Fatal(err)
	}
	h := providers.HealthSummary(dir)["pricewin"]
	if h.TotalCalls != 2 || h.TimeoutWithResultsCount != 1 || h.TimeoutWithoutResultsCount != 1 || h.PartialCount != 1 ||
		h.TimeoutCount != 1 || h.TotalResults != 53 || h.UsableRate != 0.5 {
		t.Fatalf("wrong timeout counts: %+v", h)
	}
}

func TestProviderTimeoutBreakdownGoogle(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))
	defer srv.Close()
	client := batchexec.NewTestClient(srv.URL)
	for _, st := range []models.ProviderStatus{
		{Status: models.StatusTimeout, Results: 10},
		{Status: models.StatusPartial, Results: 20, Error: "private route: context deadline exceeded"},
		{Status: models.StatusPartial, Results: 30, Reason: "page_limit", Error: "private route"},
		{Status: models.StatusTimeout, Error: "private route"},
	} {
		ctx, record := ObserveGoogleSearch(WithGoogleHealth(t.Context()), "google_hotels", "hotels")
		if _, _, err := client.Get(ctx, srv.URL); err != nil {
			t.Fatal(err)
		}
		record(st)
	}
	dir, err := providers.HealthLogDir()
	if err != nil {
		t.Fatal(err)
	}
	entries, err := providers.ReadHealthLog(dir, 0)
	if err != nil || len(entries) != 4 {
		t.Fatalf("missing observations: %+v %v", entries, err)
	}
	for _, e := range entries {
		if e.Error != "" && e.Error != "google_hotels search: timeout" {
			t.Fatalf("recorded private Google error: %+v", e)
		}
	}
	h := providers.HealthSummary(dir)["google_hotels"]
	if h.TimeoutWithResultsCount != 2 || h.TimeoutWithoutResultsCount != 1 || h.PartialCount != 3 ||
		h.TimeoutCount != 1 || h.TotalResults != 60 || h.UsableRate != 0.75 {
		t.Fatalf("wrong timeout counts: %+v", h)
	}
}
