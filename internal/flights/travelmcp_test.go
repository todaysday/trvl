package flights

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/batchexec"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/testutil"
)

func TestMCPFlightPollingStartsBeforeGoogleCompletes(t *testing.T) {
	started := make(chan struct{})
	testutil.ConfigureMCPSource(t, "go2trip", map[string]func(map[string]any) any{"search_flights": func(map[string]any) any {
		close(started)
		return map[string]any{"flights": []any{}}
	}})
	body := makeFlightResponseBody(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Error("independent MCP polling waited for Google discovery")
		}
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	result, err := SearchFlightsWithClient(context.Background(), batchexec.NewTestClient(srv.URL), "HEL", "NRT", "2027-07-11", SearchOptions{Sources: []string{"google_flights", "go2trip"}, Currency: "EUR", NoHacks: true})
	if err != nil || result == nil || !result.Success {
		t.Fatalf("parallel polling: %#v %v", result, err)
	}
}

func TestMCPGo2TripNativeReturnAndComposedQuotes(t *testing.T) {
	var calls atomic.Int32
	testutil.ConfigureMCPSource(t, "go2trip", map[string]func(map[string]any) any{"search_flights": func(args map[string]any) any {
		calls.Add(1)
		from, to, date := args["origin"].(string), args["destination"].(string), args["departure_date"].(string)
		leg := func(from, to, date string) map[string]any {
			return map[string]any{"duration_minutes": 90, "flights": []any{map[string]any{"from": from, "to": to, "departure_local": date + "T10:00", "arrival_local": date + "T11:30", "flight_number": "PR123", "duration_minutes": 90, "cabin": "Y", "brand": "FLEX", "checked_bag_included": true}}}
		}
		row := map[string]any{"id": from + date, "outbound": leg(from, to, date), "price": 200, "currency": "USD", "deep_link": "https://example.test/offer/" + from + date}
		if ret, ok := args["return_date"].(string); ok {
			row["price"] = 300
			row["inbound"] = leg(to, from, ret)
		}
		return map[string]any{"flights": []any{row}, "total": 1}
	}})
	opts := SearchOptions{Sources: []string{"go2trip"}, Adults: 2, Currency: "USD", ReturnDate: "2027-04-04", NoHacks: true}
	result, err := SearchFlightsWithClient(context.Background(), batchexec.NewClient(), "MNL", "CEB", "2027-04-01", opts)
	if err != nil || result == nil || len(result.Flights) != 2 {
		t.Fatalf("round trip: %#v %v", result, err)
	}
	if calls.Load() != 3 {
		t.Fatalf("requests=%d; want two one ways and one native return", calls.Load())
	}
	var native, composed *models.FlightResult
	for i := range result.Flights {
		f := &result.Flights[i]
		if f.FareType == models.FareRoundTrip {
			native = f
		}
		if f.FareType == models.FareSplitTickets {
			composed = f
		}
	}
	if native == nil || native.Price != 150 || len(native.Sources) != 1 || native.Sources[0].Price != 300 || len(native.SourceRefs) == 0 || native.Legs[1].Direction != "inbound" {
		t.Fatalf("native fare lost: %#v", native)
	}
	if composed == nil || composed.Price != 200 || len(composed.SegmentSources) != 2 || len(composed.SourceRefs) != 2 || composed.SegmentSources[0].BookingURL == "" {
		t.Fatalf("composed references lost: %#v", composed)
	}
	if len(composed.SegmentSources[0].SegmentSources) != 1 || composed.SegmentSources[0].SegmentSources[0].Price != 200 {
		t.Fatal("original group quote was overwritten")
	}
	for _, s := range result.ProviderStatuses {
		if s.Status == models.StatusOK && s.ID != "native_roundtrip:go2trip" && s.ID != "outbound:go2trip" && s.ID != "inbound:go2trip" && s.ID != "roundtrip_composer" && s.ID != "native_return_enrichment" {
			t.Errorf("unselected source answered: %#v", s)
		}
	}
}

func TestMCPFlightUnknownSourceRejectedBeforeSearch(t *testing.T) {
	called := false
	_, err := SearchFlightsWithClient(context.Background(), nil, "MNL", "CEB", "2027-04-01", SearchOptions{Sources: []string{"not_a_source"}, SearchOverride: func(context.Context, string, string, string, SearchOptions) (*models.FlightSearchResult, error) {
		called = true
		return nil, nil
	}})
	if err == nil || called {
		t.Fatal("unknown source reached search")
	}
}

func TestMCPFlightCurrencyNormalizationKeepsGroupQuote(t *testing.T) {
	party := 2
	rows := []models.FlightResult{{Provider: "go2trip", Price: 100, Currency: "USD", Legs: []models.FlightLeg{{FlightNumber: "AA123", DepartureAirport: models.AirportInfo{Code: "JFK"}, ArrivalAirport: models.AirportInfo{Code: "LHR"}, DepartureTime: "2027-04-01T10:00", ArrivalTime: "2027-04-01T11:00"}}, Sources: []models.PriceSource{{Provider: "go2trip", Price: 200, Currency: "USD", PriceBasis: "group_total", Passengers: &party, SourceRefs: []models.SourceRef{{Source: "go2trip", ID: "offer"}}}}}}
	normalizeFlightCurrencies(context.Background(), rows, "EUR", func(_ context.Context, amount float64, from, to string) (float64, string) { return amount * 0.8, to })
	rows = models.ResolveFlightSources(rows)
	if len(rows) != 1 || rows[0].Price != 80 || rows[0].Currency != "EUR" || rows[0].Sources[0].Price != 200 || rows[0].Sources[0].Currency != "USD" || rows[0].Sources[0].ComparablePrice != 160 {
		t.Fatalf("FX quote changed: %#v", rows)
	}
}

func TestMCPFlightCancellationRetainsAccumulatedPages(t *testing.T) {
	task := providerTask{name: "deadline_fixture", timeout: 5 * time.Millisecond, run: func(ctx context.Context) providerOutcome {
		<-ctx.Done()
		time.Sleep(time.Millisecond)
		return providerOutcome{flights: []models.FlightResult{{Price: 100, Currency: "USD"}}, status: models.ProviderStatus{ID: "deadline_fixture", Status: models.StatusPartial, Results: 1, Error: "poll deadline"}}
	}}
	outcomes := runProviderTasks(context.Background(), []providerTask{task}, 1, time.Millisecond)
	if len(outcomes[0].flights) != 1 || outcomes[0].status.Status != models.StatusPartial {
		t.Fatalf("deadline discarded pages: %#v", outcomes)
	}
}

func TestMCPGo2TripNativeReturnHonorsFareFilters(t *testing.T) {
	testutil.ConfigureMCPSource(t, "go2trip", map[string]func(map[string]any) any{"search_flights": func(args map[string]any) any {
		from, to, date := args["origin"].(string), args["destination"].(string), args["departure_date"].(string)
		leg := func(from, to, date string) map[string]any {
			return map[string]any{"duration_minutes": 90, "flights": []any{map[string]any{"from": from, "to": to, "departure_local": date + "T10:00", "arrival_local": date + "T11:30", "flight_number": "PR123", "duration_minutes": 90}}}
		}
		row := map[string]any{"id": "native-filter", "outbound": leg(from, to, date), "price": 200, "currency": "USD"}
		if ret, ok := args["return_date"].(string); ok {
			row["price"] = 300
			row["inbound"] = leg(to, from, ret)
		}
		return map[string]any{"flights": []any{row}}
	}})
	opts := SearchOptions{Sources: []string{"go2trip"}, Adults: 2, Currency: "USD", ReturnDate: "2027-06-04", MaxPrice: 140, NoHacks: true}
	result, err := SearchFlightsWithClient(context.Background(), batchexec.NewClient(), "MNL", "CEB", "2027-06-01", opts)
	if err != nil || result == nil {
		t.Fatalf("round trip: %#v %v", result, err)
	}
	if len(result.Flights) != 0 {
		t.Fatalf("native return bypassed total fare filter: %#v", result.Flights)
	}
}

func TestMCPCompletedReturnSurvivesSharedDeadline(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ready := make(chan providerOutcome, 1)
	ready <- providerOutcome{flights: []models.FlightResult{{Price: 123, Currency: "EUR"}}, status: models.ProviderStatus{ID: "native_roundtrip:go2trip", Status: models.StatusPartial, Results: 1}}
	got := awaitBridgeNativeReturn(ctx, ready)
	if len(got.flights) != 1 || got.status.Status != models.StatusPartial {
		t.Fatalf("completed source lost to outer deadline: %#v", got)
	}
}

func TestMCPNativeUnsupportedOptionsDoNotClaimComplete(t *testing.T) {
	for _, source := range []string{"kiwi", "skiplagged"} {
		t.Run(source, func(t *testing.T) {
			result, _ := SearchFlightsWithClient(context.Background(), batchexec.SharedClient(), "HEL", "LHR", "2027-08-11", SearchOptions{Sources: []string{source}, CheckedBags: 1, NoHacks: true})
			if result == nil || result.Success || result.Completeness.State != models.CompletenessBlocked {
				t.Fatalf("unsupported options became a complete empty search: %#v", result)
			}
			found := false
			for _, status := range result.ProviderStatuses {
				if status.ID == source {
					found = true
					if status.Status != models.StatusSkipped || status.Reason != models.ReasonUnsupported {
						t.Fatalf("unsupported reason missing: %+v", status)
					}
				} else if status.Reason != "not_selected" {
					t.Fatalf("unselected source changed: %+v", status)
				}
			}
			if !found {
				t.Fatal("selected source outcome missing")
			}
		})
	}
	ctx := disableSkiplaggedOneWay(context.Background())
	outcome := runSkiplaggedProvider(ctx, batchexec.SharedClient(), "HEL", "LHR", "2027-08-11", SearchOptions{CheckedBags: 1})
	if outcome.status.Status != models.StatusSkipped || outcome.status.Reason == models.ReasonUnsupported {
		t.Fatalf("round-trip suppression became unsupported: %+v", outcome.status)
	}
}
