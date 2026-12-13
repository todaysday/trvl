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
	"github.com/MikkoParkkola/trvl/internal/testutil"
)

func TestGoogleCode13KeepsSelectedFareWithoutExtraSearches(t *testing.T) {
	t.Setenv("TRVL_PREFETCH", "0")
	t.Setenv("HOME", t.TempDir())
	var google, pricewin, savings atomic.Int32
	withStubComposer(t, func(context.Context, HackComposeRequest) *models.HackSaving {
		savings.Add(1)
		return nil
	})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		google.Add(1)
		_, _ = w.Write([]byte(`[["wrb.fr",null,null,null,null,[13]]]`))
	}))
	defer server.Close()
	client := batchexec.NewTestClient(server.URL)
	date := time.Now().UTC().AddDate(0, 0, 42).Format(time.DateOnly)
	testutil.ConfigureMCPSource(t, "pricewin", map[string]func(map[string]any) any{"search_flights_live": func(args map[string]any) any {
		pricewin.Add(1)
		return map[string]any{"status": "completed", "outboundFlights": []any{map[string]any{
			"flightNumber": "PR2841", "price": 68, "currency": "USD", "duration": 80,
			"departure": map[string]any{"airport": "MNL", "time": "02:25", "date": date},
			"arrival":   map[string]any{"airport": "CEB", "time": "03:45", "date": date},
		}}}
	}})
	opts := SearchOptions{Adults: 2, Currency: "USD", Sources: []string{"google_flights", "pricewin"}}
	result, err := SearchFlightsWithClient(t.Context(), client, "MNL", "CEB", date, opts)
	if err != nil || result == nil || !result.Success || result.Count != 1 || result.Completeness.State != models.CompletenessPartial {
		t.Fatalf("missing independent results: %+v, %v", result, err)
	}
	st := result.ProviderStatuses[0]
	if st.FixHintCode != googleCooldownCode || st.EffectiveReason() != models.ReasonRateLimited ||
		!strings.Contains(st.Error, "RPC code 13") || !strings.Contains(st.Error, "local Flights cooldown") ||
		!client.GoogleCooldownUntil().IsZero() || client.GoogleFlightsCooldownUntil().IsZero() {
		t.Fatalf("wrong refusal scope: %+v", st)
	}
	f := result.Flights[0]
	if f.Price != 34 || len(f.Sources) != 1 || f.Sources[0].Price != 68 || google.Load() != 1 || pricewin.Load() != 1 || savings.Load() != 0 {
		t.Fatalf("incorrect prices or redundant searches: %+v google=%d pricewin=%d savings=%d", f, google.Load(), pricewin.Load(), savings.Load())
	}
}

func TestFlightBridgeBudgetAndComposedSearch(t *testing.T) {
	tasks := bridgeFlightTasks("MNL", "CEB", "2027-04-01", SearchOptions{Sources: []string{"pricewin"}})
	if len(tasks) != 1 || tasks[0].timeout != 20*time.Second {
		t.Fatalf("unexpected PriceWin budget: %+v", tasks)
	}
	var calls atomic.Int32
	withStubComposer(t, func(context.Context, HackComposeRequest) *models.HackSaving {
		calls.Add(1)
		return nil
	})
	for _, id := range []string{"pricewin", "inbound:pricewin", "outbound:virail", "native_roundtrip:go2trip"} {
		result := okFlightResult()
		result.ProviderStatuses = []models.ProviderStatus{{ID: id, Status: models.StatusOK}}
		attachFlightHackSaving(t.Context(), result, "MNL", "CEB", "2027-04-01", SearchOptions{})
	}
	if calls.Load() != 0 {
		t.Fatal("a completed MCP flight search started another route search")
	}
	if usedFlightBridge([]models.ProviderStatus{{ID: "pricewin", Status: models.StatusSkipped}, {ID: "kiwi", Status: models.StatusOK}}) {
		t.Fatal("skipped bridge disabled savings on a native search")
	}
}

func TestFlightBridgeVirailNoSpeculativeCalls(t *testing.T) {
	t.Setenv("TRVL_PREFETCH", "1")
	t.Setenv("HOME", t.TempDir())
	date := time.Now().UTC().AddDate(0, 0, 45).Format(time.DateOnly)
	var calls atomic.Int32
	testutil.ConfigureMCPSource(t, "virail", map[string]func(map[string]any) any{
		"search_transport": func(args map[string]any) any {
			calls.Add(1)
			if args["departure"] != "Manila" || args["arrival"] != "Cebu" || args["date"] != date {
				t.Errorf("unexpected city/date: %+v", args)
			}
			return map[string]any{"status": "success", "trips": []any{map[string]any{
				"transport": []any{"flight"}, "departureName": "Manila", "arrivalName": "Cebu",
				"departureTime": date + "T09:00", "arrivalTime": date + "T10:20", "durationMin": 80,
				"carrier": "Philippine", "transfers": 0, "price": 120, "currency": "USD",
			}}}
		},
	})
	// A speculative prefetch is detached from the caller and would normally
	// run another three searches. Count attempts without actually running them.
	var prefetched atomic.Int32
	prev := flightPrefetchFn
	t.Cleanup(func() { flightPrefetchFn = prev })
	flightPrefetchFn = func(context.Context, *batchexec.Client, flightPrefetchTarget, SearchOptions) { prefetched.Add(1) }
	result, err := SearchFlightsWithClient(t.Context(), batchexec.NewTestClient("http://127.0.0.1:1"), "MNL", "CEB", date, SearchOptions{Sources: []string{"virail"}, Adults: 2, Currency: "USD"})
	if err != nil || result == nil || !result.Success || len(result.Flights) != 1 || result.Flights[0].Price != 60 || result.Flights[0].Sources[0].Price != 120 {
		t.Fatalf("lost flight or party fare: %+v %v", result, err)
	}
	if calls.Load() != 1 || prefetched.Load() != 0 || !usedFlightBridge(result.ProviderStatuses) {
		t.Fatalf("unexpected secondary searches %d, prefetch %d", calls.Load(), prefetched.Load())
	}
}
