package flights

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
	"github.com/MikkoParkkola/trvl/internal/testutil"
)

func TestNativeReturnVariantsReuseEveryQuery(t *testing.T) {
	var calls atomic.Int32
	const depart, ret = "2027-02-01", "2027-02-10"
	testutil.ConfigureMCPSource(t, "go2trip", map[string]func(map[string]any) any{"search_flights": func(args map[string]any) any {
		calls.Add(1)
		from, to, date := args["origin"].(string), args["destination"].(string), args["departure_date"].(string)
		leg := func(from, to, day string) map[string]any {
			return map[string]any{"flights": []any{map[string]any{"from": from, "to": to, "departure_local": day + "T10:00", "arrival_local": day + "T11:00", "flight_number": "KL 101"}}}
		}
		row := map[string]any{"id": from + date, "currency": "EUR", "price": 200, "outbound": leg(from, to, date)}
		if back, ok := args["return_date"].(string); ok {
			row["price"] = 360
			row["inbound"] = leg(to, from, back)
		}
		return map[string]any{"flights": []any{row}, "total": 1}
	}})
	called := false
	withStubComposer(t, func(ctx context.Context, req HackComposeRequest) *models.HackSaving {
		called = true
		for _, q := range []struct {
			from, to, date, back string
			price                float64
		}{
			{"AMS", "CDG", depart, ret, 180}, {"AMS", "CDG", depart, "", 100}, {"CDG", "AMS", ret, "", 100},
		} {
			got, err := SearchFlights(ctx, q.from, q.to, q.date, SearchOptions{ReturnDate: q.back})
			if err != nil || got == nil || len(got.Flights) == 0 || got.Flights[0].Price != q.price {
				t.Fatalf("detector missed %+v: %v %+v", q, err, got)
			}
		}
		return nil
	})
	leg := func(from, to, day, direction string) models.FlightLeg {
		return models.FlightLeg{Direction: direction, AirlineCode: "KL", FlightNumber: "101", DepartureAirport: models.AirportInfo{Code: from}, ArrivalAirport: models.AirportInfo{Code: to}, DepartureTime: day + "T10:00", ArrivalTime: day + "T11:00"}
	}
	opts := SearchOptions{Sources: []string{"go2trip", "afklm"}, Adults: 2, Currency: "EUR", Airlines: []string{"KL"}, ReturnDate: ret,
		afklmTestFlights: []models.FlightResult{{Provider: "afklm", Price: 195, Currency: "EUR", FareType: models.FareRoundTrip, Legs: []models.FlightLeg{leg("AMS", "CDG", depart, "outbound"), leg("CDG", "AMS", ret, "inbound")}}}}
	result, err := SearchFlights(context.Background(), "AMS", "CDG", depart, opts)
	if err != nil || result == nil || len(result.Flights) != 2 || len(result.Flights[0].Sources) != 2 || result.Flights[1].FareType != models.FareSplitTickets || !called || calls.Load() != 3 {
		t.Fatalf("want one confirmed and one split product after three Go2Trip calls: calls=%d, %v, %+v", calls.Load(), err, result)
	}
}

func TestConfirmedReturnsPreserveVariantsAndSeparateProducts(t *testing.T) {
	base := models.FlightResult{Provider: "afklm", Price: 210, Currency: "EUR", FareType: models.FareRoundTrip, BookingURL: "https://direct.test/1",
		Legs: []models.FlightLeg{
			{Direction: "outbound", AirlineCode: "KL", FlightNumber: "100", DepartureTime: "2027-03-01T10:30", ArrivalTime: "2027-03-01T12:00", DepartureAirport: models.AirportInfo{Code: "AMS"}, ArrivalAirport: models.AirportInfo{Code: "CDG"}},
			{Direction: "inbound", AirlineCode: "KL", FlightNumber: "101", DepartureTime: "2027-03-04T13:30", ArrivalTime: "2027-03-04T15:00", DepartureAirport: models.AirportInfo{Code: "CDG"}, ArrivalAirport: models.AirportInfo{Code: "AMS"}},
		}}
	bags, adults := 1, 2
	base.CheckedBagsIncluded = &bags
	deal := base.Clone()
	deal.Legs[0].FlightNumber = "KL 100"
	deal.Provider, deal.Price, deal.BookingURL = "go2trip", 190, "https://seller.test/1"
	deal.Sources = []models.PriceSource{{Provider: deal.Provider, Seller: "seller", RateID: "basic", BookingURL: deal.BookingURL,
		Price: 380, Currency: "EUR", PriceBasis: "group_total", Passengers: &adults, FareType: models.FareRoundTrip, FlightLegs: deal.Legs}}
	split := base.Clone()
	split.FareType = models.FareSplitTickets
	shell := base.Clone()
	shell.FareType = ""
	shell.Legs = shell.Legs[:1]
	shell.Warnings = []string{googleNativeRoundTripWarning}
	suggestion := attachReturnLeg(shell, models.FlightResult{Legs: base.Legs[1:]})
	different := base.Clone()
	different.Legs[1].FlightNumber = "102"
	rows := []models.FlightResult{base, deal, deal.Clone(), split, shell, suggestion, different}
	got := mergeConfirmedReturns(rows, SearchOptions{})
	if len(got) != 5 || len(got[0].Sources) != 2 || got[0].Price != 190 || got[0].BookingURL != deal.BookingURL || got[0].CheckedBagsIncluded != nil {
		t.Fatalf("invalid return variants: %+v", got)
	}
	found := false
	for _, q := range got[0].Sources {
		if q.Seller == "seller" && q.RateID == "basic" && q.Price == 380 && q.BookingURL == deal.BookingURL && q.Passengers != nil && *q.Passengers == 2 {
			found = true
		}
	}
	if !found {
		t.Fatal("raw seller or group price lost")
	}
	bagged := mergeConfirmedReturns(rows[:3], SearchOptions{RequireCheckedBag: true})
	if len(bagged) != 1 || len(bagged[0].Sources) != 2 || bagged[0].BookingURL != base.BookingURL || bagged[0].Price != 210 {
		t.Fatalf("ineligible source supplied headline: %+v", bagged)
	}
	if deal.Sources[0].MatchesRequest != nil {
		t.Fatal("mutated caller's offer")
	}
}

func TestFlightSavingsReuseBaselineAndBothLegs(t *testing.T) {
	client, requests := countingFlightsServer(t)
	const from, to, depart, ret = "HEL", "NRT", "2027-02-01", "2027-02-10"
	opts := SearchOptions{Sources: []string{"google_flights"}, ReturnDate: ret, Currency: "EUR", Adults: 2, CabinClass: models.Business, MaxStops: models.OneStop, MaxPrice: 600,
		MaxDuration: 1200, CarryOnBags: 1, CheckedBags: 1, RequireCheckedBag: true, Airlines: []string{"AY"}, Alliances: []string{"ONEWORLD"}, DepartAfter: "08:00", DepartBefore: "18:00", FirstResult: true, ExcludeBasic: true}
	result := func(price float64) *models.FlightSearchResult {
		return &models.FlightSearchResult{Success: true, Count: 1, Flights: []models.FlightResult{{Price: price, Currency: "EUR", Sources: []models.PriceSource{{Price: price}}}}}
	}
	rt, out, in := result(300), result(100), result(120)
	rt.Flights = append(rt.Flights, models.FlightResult{Price: 12, Currency: "USD"})
	rt.Count++
	withStubComposer(t, func(ctx context.Context, req HackComposeRequest) *models.HackSaving {
		if req.NaivePrice != 300 || req.Currency != "EUR" || req.Passengers != 2 {
			t.Fatalf("wrong baseline %+v", req)
		}
		for _, q := range []struct {
			from, to, date, ret string
			price               float64
		}{
			{from, to, depart, ret, 300}, {from, to, depart, "", 100}, {to, from, ret, "", 120}, {from, to, depart, ret, 300},
		} {
			got, err := SearchFlights(ctx, q.from, q.to, q.date, SearchOptions{ReturnDate: q.ret})
			if err != nil || got == nil || len(got.Flights) == 0 || got.Flights[0].Price != q.price || got.Flights[0].Sources[0].Price != q.price {
				t.Fatalf("missed seed for %+v: %v %+v", q, err, got)
			}
			got.Flights[0].Sources[0].Price = 0
		}
		if n := requests.Load(); n != 0 {
			t.Fatalf("repeated %d completed queries", n)
		}
		var called bool
		_, err := SearchFlights(ctx, "TLL", to, depart, SearchOptions{SearchOverride: func(_ context.Context, _, _, _ string, got SearchOptions) (*models.FlightSearchResult, error) {
			called = true
			if got.ReturnDate != "" || got.Adults != 2 || got.CabinClass != opts.CabinClass || got.Currency != "EUR" || got.CheckedBags != 1 || got.CarryOnBags != 1 || !got.RequireCheckedBag || !got.ExcludeBasic || got.MaxPrice != 600 || got.MaxDuration != 1200 || got.MaxStops != opts.MaxStops || got.DepartAfter != "08:00" || got.DepartBefore != "18:00" || !slices.Equal(got.Airlines, opts.Airlines) || !slices.Equal(got.Alliances, opts.Alliances) || !slices.Equal(got.Sources, opts.Sources) {
				t.Fatalf("alternate dropped query constraints: %+v", got)
			}
			return result(90), nil
		}})
		if err != nil || !called {
			t.Fatalf("missing route not searched: %v", err)
		}
		_, _ = SearchFlights(ctx, from, to, depart, SearchOptions{Adults: 3})
		if n := requests.Load(); n != 1 {
			t.Fatalf("different party must have a separate query, got %d requests", n)
		}
		return nil
	})
	attachFlightHackSaving(context.Background(), rt, from, to, depart, opts, flightSavingsInput{client: client, outbound: out, inbound: in})
	if rt.Flights[0].Sources[0].Price != 300 || out.Flights[0].Sources[0].Price != 100 || in.Flights[0].Sources[0].Price != 120 {
		t.Fatal("detector mutated baseline")
	}
}

func TestMultiAirportSelectionBeforeAFKLMAndDuplicatePairs(t *testing.T) {
	ctx, err := sources.With(context.Background(), []string{"kiwi"})
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	opts := SearchOptions{ReturnDate: "2027-01-06", afklmTestFlights: []models.FlightResult{{Provider: "afklm", Price: 25, Currency: "EUR"}}, SearchOverride: func(_ context.Context, _, _, _ string, child SearchOptions) (*models.FlightSearchResult, error) {
		calls.Add(1)
		if !child.NoHacks {
			t.Error("discarded airport-pair searches should not run savings detectors")
		}
		if !slices.Equal(child.Sources, []string{"kiwi"}) {
			t.Errorf("wrong sources %v", child.Sources)
		}
		return &models.FlightSearchResult{Success: true}, nil
	}}
	got, err := SearchMultiAirport(ctx, []string{"AMS", "AMS"}, []string{"CDG", "CDG"}, "2027-01-01", opts)
	if err != nil || got == nil || len(got.Flights) != 0 || len(got.ProviderStatuses) != 0 || calls.Load() != 1 {
		t.Fatalf("unexpected fanout: calls=%d result=%+v err=%v", calls.Load(), got, err)
	}
	opts.Sources = []string{"afklm"}
	_, err = SearchMultiAirport(ctx, []string{"AMS"}, []string{"CDG"}, "2027-01-01", opts)
	if err == nil || calls.Load() != 1 {
		t.Fatalf("conflict should fail before fanout: %v %d", err, calls.Load())
	}
}
