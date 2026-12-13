package travelmcp

import (
	"encoding/json"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/mcpbridge"
	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestVirailTextAndStructuredCompletion(t *testing.T) {
	// Official viraildev/virail-mcp src/index.ts returns prose only when
	// trips is empty, whether the underlying search finished or timed out.
	const date = "2027-04-05"
	const route = "from Paris to Lyon on " + date
	const trips = "\n\n" + `[{"transport":["train"],"price":84,"currency":"EUR"}]`
	for _, tt := range []struct {
		name     string
		response mcpbridge.Result
		want     string
		count    int
	}{
		{"empty prose", mcpbridge.Result{Text: "No connections found " + route + "."}, models.StatusPartial, 0},
		{"wrong destination", mcpbridge.Result{Text: "No connections found from Paris to Nice on " + date + "."}, models.StatusFailed, 0},
		{"unexpected message", mcpbridge.Result{Text: "An error occurred."}, models.StatusFailed, 0},
		{"text rows", mcpbridge.Result{Text: "Found 1 option(s) " + route + ":" + trips}, models.StatusOK, 1},
		{"wrong count", mcpbridge.Result{Text: "Found 2 option(s) " + route + ":" + trips}, models.StatusFailed, 0},
		{"still searching", mcpbridge.Result{Text: "Found 1 option(s) " + route + " (search was still in progress when this returned — results may be incomplete):" + trips}, models.StatusPartial, 1},
		{"structured success", mcpbridge.Result{Data: json.RawMessage(`{"status":"success","trips":[]}`)}, models.StatusOK, 0},
		{"structured partial", mcpbridge.Result{Data: json.RawMessage(`{"status":"partial","trips":[]}`)}, models.StatusPartial, 0},
		{"structured failed", mcpbridge.Result{Data: json.RawMessage(`{"status":"failed","trips":[]}`)}, models.StatusFailed, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rows, err := decodeVirailTrips(tt.response, "Paris", "Lyon", date)
			s := providerStatus("virail", len(rows), err)
			if s.Status != tt.want || s.Results != tt.count || (s.Status == models.StatusPartial && s.Reason != "completion_unknown") {
				t.Fatalf("incorrect completion: %+v", s)
			}
		})
	}
}

func TestVirailCityNormalizationAndFlightQuote(t *testing.T) {
	var calls atomic.Int32
	const date = "2027-04-05"
	fixtureSource(t, "virail", map[string]func(map[string]any) any{
		"search_transport": func(args map[string]any) any {
			calls.Add(1)
			if args["departure"] != "Manila" || args["arrival"] != "Cebu" || args["adults"] != float64(2) || args["date"] != date {
				t.Errorf("unexpected arguments: %+v", args)
			}
			return map[string]any{"status": "success", "trips": []any{
				map[string]any{"id": "PR1", "transport": []any{"flight"}, "departureName": "Manila", "arrivalName": "Cebu", "departureTime": date + "T10:00", "arrivalTime": date + "T11:20", "price": 142, "currency": "USD", "durationMin": 80},
				map[string]any{"id": "F2", "transport": []any{"ferry"}, "departureName": "Manila", "arrivalName": "Cebu", "price": 80, "currency": "USD"},
			}}
		},
	})
	ctx := WithRequestCache(t.Context())
	flights, status := SearchFlights(ctx, "virail", FlightRequest{Origin: "MNL", Destination: "CEB", Adults: 2, Date: date})
	if status.Status != models.StatusOK || len(flights) != 1 {
		t.Fatalf("missing flight: %+v %+v", status, flights)
	}
	f := flights[0]
	if f.Price != 71 || f.Sources[0].Price != 142 || f.Legs[0].DepartureAirport.Name != "Manila" || f.Legs[0].ArrivalAirport.Name != "Cebu" || f.Legs[0].DepartureAirport.Code != "" || !slices.Contains(f.Warnings, "airport_pair_unverified") {
		t.Fatalf("incorrect party quote or invented airport: %+v", f)
	}
	rows, ground := SearchGround(ctx, "virail", GroundRequest{From: "Manila", To: "Cebu", Adults: 2, Date: date})
	if ground.Status != models.StatusOK || len(rows) != 1 || calls.Load() != 1 {
		t.Fatalf("mode sharing failed: %+v %+v calls=%d", rows, ground, calls.Load())
	}
	_, tooMany := SearchGround(ctx, "virail", GroundRequest{From: "Paris", To: "Lyon", Adults: 10, Date: date})
	if tooMany.Status != models.StatusSkipped || calls.Load() != 1 {
		t.Fatalf("invalid party was sent to source: %+v", tooMany)
	}
}

func TestPriceWinFlightKeepsLastSnapshotOnPollFailure(t *testing.T) {
	var polls atomic.Int32
	fixtureSource(t, "pricewin", map[string]func(map[string]any) any{
		"search_flights_live": func(map[string]any) any { return map[string]any{"sessionId": "A", "status": "processing"} },
		"poll_flight_results": func(args map[string]any) any {
			if args["limit"] != float64(100) || args["offset"] != float64(0) || args["sessionId"] != "A" {
				t.Errorf("unexpected page: %+v", args)
			}
			switch polls.Add(1) {
			case 1:
				return map[string]any{"status": "processing", "outboundFlights": []any{map[string]any{"departure": map[string]any{"airport": "MNL"}, "arrival": map[string]any{"airport": "CEB"}, "price": 68, "currency": "USD"}}}
			case 2:
				return map[string]any{"status": "processing", "outboundFlights": []any{}}
			default:
				return map[string]any{"status": "failed", "outboundFlights": []any{}}
			}
		},
	})
	rows, status := SearchFlights(t.Context(), "pricewin", FlightRequest{Origin: "MNL", Destination: "CEB", Date: "2027-04-05", Adults: 2})
	if status.Status != models.StatusPartial || len(rows) != 1 || rows[0].Price != 34 || rows[0].Sources[0].Price != 68 || polls.Load() != 3 {
		t.Fatalf("partial quote lost: %+v %+v polls=%d", rows, status, polls.Load())
	}
}

func TestPriceWinFlightPageSizeAndRawOffsets(t *testing.T) {
	for _, max := range []int{30, 50, 250} {
		limit := priceWinFlightLimit(map[string]any{"properties": map[string]any{"limit": map[string]any{"maximum": max}}})
		if limit != min(max, 100) {
			t.Fatalf("advertised maximum %d, requested %d", max, limit)
		}
	}
	var polls atomic.Int32
	fixtureSource(t, "pricewin", map[string]func(map[string]any) any{
		"search_flights_live": func(map[string]any) any { return map[string]any{"sessionId": "A", "status": "processing"} },
		"poll_flight_results": func(args map[string]any) any {
			i := polls.Add(1)
			if args["limit"] != float64(100) || args["offset"] != float64(i-1) || i > 2 {
				t.Errorf("unexpected page: %+v", args)
			}
			return map[string]any{"status": "completed", "totalOutbound": 2, "outboundFlights": []any{map[string]any{"departure": map[string]any{"airport": "MNL"}, "arrival": map[string]any{"airport": "CEB"}, "price": 68 + i*2, "currency": "USD"}}}
		},
	})
	rows, status := SearchFlights(t.Context(), "pricewin", FlightRequest{Origin: "MNL", Destination: "CEB", Date: "2027-04-05", Adults: 2})
	if status.Status != models.StatusOK || len(rows) != 2 || rows[0].Price != 35 || rows[1].Price != 36 || polls.Load() != 2 {
		t.Fatalf("short pages lost: %+v %+v polls=%d", rows, status, polls.Load())
	}
}
