package flights

import (
	"context"
	"fmt"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/testutil"
)

func TestRoundTripRanksAllEligiblePairsBeforeLimit(t *testing.T) {
	var out, in []models.FlightResult
	for i := 0; i < 30; i++ {
		o := owFlight("A", "USD", float64(50+i), "MNL", "CEB")
		r := owFlight("B", "USD", float64(40+i), "CEB", "MNL")
		o.Legs[0].DepartureTime = "2027-02-01T10:45"
		r.Legs[0].ArrivalTime = "2027-02-10T14:30"
		if i == 29 {
			o.Duration, r.Duration = 40, 42
			o.Legs[0].DepartureTime = "2027-02-01T09:00:00Z"
			r.Legs[0].ArrivalTime = "2027-02-10T12:30:00"
		}
		out = append(out, o)
		in = append(in, r)
	}
	for _, tc := range []struct {
		order  models.SortBy
		budget int
		price  float64
	}{
		{models.SortDuration, 0, 148}, {models.SortDepartureTime, 0, 119}, {models.SortArrivalTime, 0, 119},
		{models.SortDuration, 95, 90}, {models.SortCheapest, 0, 90},
	} {
		results, cut := composeRoundTrips(out, in, SearchOptions{SortBy: tc.order, Currency: "USD", MaxPrice: tc.budget})
		if len(results) != roundTripMaxResults || !cut || results[0].Price != tc.price {
			t.Fatalf("sort %s budget %d: %d rows cut %v top %v, want %v", tc.order, tc.budget, len(results), cut, results[0].Price, tc.price)
		}
	}
}

func TestFlightSortSeparatesCurrencyAndUnknownDuration(t *testing.T) {
	rows := []models.FlightResult{{Price: 1, Currency: "EUR"}, {Price: 100, Currency: "USD", Duration: 50}, {Price: 99, Currency: "USD", Duration: 70}}
	SortFlightResults(rows, models.SortCheapest, "USD")
	if rows[0].Price != 99 || LowestFareIndex(rows, "") != -1 || LowestFareIndex(rows, "USD") != 0 {
		t.Fatalf("currency: %+v", rows)
	}
	SortFlightResults(rows, models.SortDuration, "USD")
	if rows[0].Price != 100 || rows[2].Duration != 0 {
		t.Fatalf("duration: %+v", rows)
	}
}

func TestPriceWinShortFlightPagesRankLateWinner(t *testing.T) {
	page := func(n int, price int) any {
		row := map[string]any{"flightNumber": fmt.Sprintf("PR1%02d", n), "airline": "Philippine", "duration": 70, "cabin": "economy", "departure": map[string]any{"airport": "MNL", "date": "2027-01-21", "time": "10:00"}, "arrival": map[string]any{"airport": "CEB", "date": "2027-01-21", "time": "11:10"}, "offers": []any{map[string]any{"agent": "Agoda", "price": price, "currency": "USD"}}}
		return map[string]any{"sessionId": "s", "status": "completed", "totalOutbound": 3, "outboundFlights": []any{row}}
	}
	testutil.ConfigureMCPSource(t, "pricewin", map[string]func(map[string]any) any{
		"search_flights_live": func(map[string]any) any { return page(1, 300) },
		"poll_flight_results": func(args map[string]any) any {
			switch args["offset"] {
			case float64(1):
				return page(2, 210)
			case float64(2):
				return page(3, 55)
			default:
				t.Errorf("unexpected page offset %v", args)
				return page(1, 300)
			}
		},
	})
	res, err := SearchFlights(context.Background(), "MNL", "CEB", "2027-01-21", SearchOptions{Sources: []string{"pricewin"}, Adults: 1, Currency: "USD", NoHacks: true})
	if err != nil || res == nil || len(res.Flights) != 3 || res.Flights[0].Price != 55 {
		t.Fatalf("result: %+v err=%v", res, err)
	}
}

func TestSkiplaggedSortAndBudgetBeforeProviderCap(t *testing.T) {
	opts := SearchOptions{SortBy: models.SortDuration, Currency: "USD", MaxDuration: 450, DepartAfter: "09:30", DepartBefore: "18:00"}
	args := buildSkiplaggedFlightSearchArgs("AMS", "HEL", "2027-02-03", opts)
	for k, want := range map[string]any{"limit": 100, "sort": "duration", "currency": "USD", "maxFlightDuration": 450, "departureTimeEarliest": 570, "departureTimeLatest": 1080} {
		if args[k] != want {
			t.Errorf("%s: got %v, want %v", k, args[k], want)
		}
	}
	if !flightDepartsWithinWindow(models.FlightResult{Legs: []models.FlightLeg{{DepartureTime: "2027-02-03T18:00:00+01:00"}}}, "09:30", "18:00") {
		t.Error("exact upper bound lost")
	}
}
