package flights

import (
	"reflect"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestTravelMCPFlightBagFilterKeepsEveryQuoteAndUsesMatchingPartyPrice(t *testing.T) {
	zero, one, two := 0, 1, 2
	legs := []models.FlightLeg{{AirlineCode: "AY", FlightNumber: "AY123",
		DepartureAirport: models.AirportInfo{Code: "HEL"}, ArrivalAirport: models.AirportInfo{Code: "LHR"},
		DepartureTime: "2027-01-10T10:00:00Z", ArrivalTime: "2027-01-10T13:00:00Z"}}
	native := models.FlightResult{Price: 100, Currency: "EUR", Provider: "google_flights", Legs: legs, CheckedBagsIncluded: &zero}
	remote := models.FlightResult{Price: 150, Currency: "EUR", Provider: "pricewin", Legs: legs,
		Sources: []models.PriceSource{
			{Provider: "pricewin", Price: 150, Currency: "EUR", RateID: "unknown-bags", FlightLegs: legs},
			{Provider: "go2trip", Price: 400, Currency: "USD", RateID: "bag-fare", PriceBasis: "group_total",
				Passengers: &two, ComparablePrice: 360, ComparableCurrency: "EUR", CheckedBagsIncluded: &one, FlightLegs: legs},
		}}
	want := remote.Clone()
	got := mergeFlightResults([]models.FlightResult{native}, nil, nil, SearchOptions{RequireCheckedBag: true, MaxPrice: 190, Currency: "EUR"}, []models.FlightResult{remote})
	if len(got) != 1 || got[0].Price != 180 || got[0].Currency != "EUR" || got[0].Provider != "go2trip" {
		t.Fatalf("matching per-person fare did not headline: %+v", got)
	}
	if len(got[0].Sources) != 3 || got[0].Savings != 0 {
		t.Fatalf("lost fares or compared excluded baggage terms: %+v", got[0])
	}
	for _, source := range got[0].Sources {
		if source.MatchesRequest == nil || *source.MatchesRequest != (source.RateID == "bag-fare") {
			t.Errorf("wrong request verdict: %+v", source)
		}
		if source.RateID == "bag-fare" && (source.Price != 400 || source.Currency != "USD" || source.PriceBasis != "group_total") {
			t.Errorf("original party quote changed: %+v", source)
		}
	}
	if !reflect.DeepEqual(remote, want) {
		t.Error("filter mutated an upstream quote")
	}
	if rows := mergeFlightResults([]models.FlightResult{native}, nil, nil, SearchOptions{RequireCheckedBag: true, MaxPrice: 170, Currency: "EUR"}, []models.FlightResult{remote}); len(rows) != 0 {
		t.Fatalf("cheap bagless fare satisfied combined filters: %+v", rows)
	}
}

func TestTravelMCPFlightBagFilterUsesStatedLegInclusionWithoutInventingCount(t *testing.T) {
	yes := true
	leg := models.FlightLeg{DepartureTime: "2027-01-10T10:00:00Z", CheckedBagIncluded: &yes}
	f := models.FlightResult{Legs: []models.FlightLeg{leg}, Sources: []models.PriceSource{{
		Provider: "go2trip", Price: 200, Currency: "EUR", FlightLegs: []models.FlightLeg{leg},
	}}}
	got := filterFlightResults([]models.FlightResult{f}, SearchOptions{RequireCheckedBag: true})
	if len(got) != 1 || got[0].CheckedBagsIncluded != nil || got[0].Legs[0].CheckedBagIncluded == nil || !*got[0].Legs[0].CheckedBagIncluded {
		t.Fatalf("leg inclusion was lost or invented an exact bag count: %+v", got)
	}
}
