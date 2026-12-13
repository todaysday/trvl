package flights

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/batchexec"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/testutil"
)

func TestGoogleFlightsBudgetAppliesToRetriesAndLegs(t *testing.T) {
	t.Setenv("TRVL_PREFETCH", "0")
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	client := batchexec.NewTestClient(server.URL)
	// A 500 normally backs off for at least 750 ms. A single provider
	// deadline must stop that wait and carry through both component legs.
	ctx := context.WithValue(t.Context(), googleFlightDeadlineKey{}, time.Now().Add(300*time.Millisecond))
	opts := SearchOptions{Sources: []string{"google_flights"}, Adults: 2, Currency: "USD", NoHacks: true, ReturnDate: "2027-02-25"}
	result, err := SearchFlightsWithClient(ctx, client, "MNL", "CEB", "2027-02-23", opts)
	if err == nil || result == nil || result.Success || hits.Load() != 1 {
		t.Fatalf("expected one timed-out Google request, got hits=%d, result=%+v, err=%v", hits.Load(), result, err)
	}
	statuses := map[string]bool{}
	for _, st := range result.ProviderStatuses {
		if st.Status == models.StatusTimeout && st.EffectiveReason() == models.ReasonTimeout {
			statuses[st.ID] = true
		}
	}
	for _, id := range []string{"native_roundtrip:google_flights", "outbound:google_flights", "inbound:google_flights"} {
		if !statuses[id] {
			t.Fatalf("missing %s timeout: %+v", id, result.ProviderStatuses)
		}
	}
	if alts := GoogleSearchAlternatives(result.ProviderStatuses, opts); len(alts) == 0 || alts[0] != "kiwi" {
		t.Fatalf("alternatives: %v", alts)
	}
	if err := ctx.Err(); err != nil {
		t.Fatalf("provider timeout affected unrelated sources: %v", err)
	}
}

func TestGoogleFlightsBudgetRespectsEarlierDeadline(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	client := batchexec.NewTestClient(server.URL)
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	_, err := searchGoogleFlightsWithClient(ctx, client, "MNL", "CEB", "2027-02-23", SearchOptions{Adults: 2, Currency: "USD"})
	if !errors.Is(err, context.DeadlineExceeded) || hits.Load() != 1 {
		t.Fatalf("earlier deadline: %v, hits=%d", err, hits.Load())
	}
}

func TestGoogleBudgetKeepsPricewin(t *testing.T) {
	t.Setenv("TRVL_PREFETCH", "0")
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	date := time.Now().UTC().AddDate(0, 0, 40).Format(time.DateOnly)
	testutil.ConfigureMCPSource(t, "pricewin", map[string]func(map[string]any) any{"search_flights_live": func(args map[string]any) any {
		return map[string]any{"status": "completed", "outboundFlights": []any{map[string]any{
			"flightNumber": "PR2841", "agent": "Agoda", "price": 68, "currency": "USD", "duration": 80,
			"departure": map[string]any{"airport": "MNL", "time": "02:25", "date": date},
			"arrival":   map[string]any{"airport": "CEB", "time": "03:45", "date": date},
		}}}
	}})
	ctx := context.WithValue(t.Context(), googleFlightDeadlineKey{}, time.Now().Add(300*time.Millisecond))
	opts := SearchOptions{Sources: []string{"google_flights", "pricewin"}, Adults: 2, Currency: "USD", NoHacks: true}
	result, err := SearchFlightsWithClient(ctx, batchexec.NewTestClient(server.URL), "MNL", "CEB", date, opts)
	if err != nil || result == nil || !result.Success || result.Count != 1 || result.Completeness.State != models.CompletenessPartial || result.ProviderStatuses[0].Status != models.StatusTimeout || result.Flights[0].Price != 34 || hits.Load() != 1 {
		t.Fatalf("lost independent quote on Google timeout: %+v, err=%v, hits=%d", result, err, hits.Load())
	}
	if alts := GoogleSearchAlternatives(result.ProviderStatuses, opts); len(alts) != 0 {
		t.Fatalf("repeated mixed request: %v", alts)
	}
}

func TestGoogleTransientAlternatives(t *testing.T) {
	opts := SearchOptions{Sources: []string{"google_flights"}, Adults: 2}
	for _, tt := range []struct {
		id, status, reason string
		want               bool
	}{
		{"google_flights", models.StatusTimeout, "", true},
		{"native_roundtrip:google_flights", models.StatusFailed, models.ReasonNetwork, true},
		{"outbound:google_flights", models.StatusError, models.ReasonDNS, true},
		{"google_flights", models.StatusRateLimited, models.ReasonUnavailable, true},
		{"google_flights", models.StatusFailed, models.ReasonBlocked, true},
		{"google_flights", models.StatusCheckedNoHit, "", false},
		{"google_flights", models.StatusSkipped, models.ReasonUnsupported, false},
		{"google_flights", models.StatusFailed, models.ReasonOther, false},
		{"kiwi", models.StatusTimeout, models.ReasonTimeout, false},
	} {
		statuses := []models.ProviderStatus{{ID: tt.id, Status: tt.status, Reason: tt.reason}}
		alts := GoogleSearchAlternatives(statuses, opts)
		if (len(alts) > 0) != tt.want {
			t.Errorf("%+v: alternatives %v", tt, alts)
		}
		restricted := opts
		restricted.CheckedBags = 1
		if alts := GoogleSearchAlternatives(statuses, restricted); len(alts) != 0 {
			t.Errorf("unsupported baggage dropped for %+v: %v", tt, alts)
		}
	}
}
