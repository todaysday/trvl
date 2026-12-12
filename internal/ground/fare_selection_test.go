package ground

import (
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestGroundFaresMatchActualClassBeforeResolution(t *testing.T) {
	party := 2
	var quotes []models.PriceSource
	for _, label := range []string{"deck", "CABIN FOR 2", "Private Cabin For 2 (per cabin)", "private cabin for two shared"} {
		cabin, basis := models.GroundFareTerms(label)
		if basis == "" {
			basis = "unverified"
		}
		quotes = append(quotes, models.PriceSource{Provider: "12go", Class: label, Cabin: cabin, Passengers: &party, SeatsLeft: &party, Price: 60, PriceBasis: basis, Currency: "USD", ComparablePrice: 60, ComparableCurrency: "USD", Provenance: models.PriceLive, SourceRefs: []models.SourceRef{{Source: "12go", ID: label}}})
	}
	rows := []models.GroundRoute{{Provider: "12go", Type: "ferry", Sources: quotes}}
	filter := func(opts SearchOptions) models.GroundRoute {
		rows := models.ResolveGroundSources(selectGroundFares([]models.GroundRoute{rows[0].Clone()}, opts))
		if len(rows) != 1 || len(rows[0].Sources) != 1 || len(rows[0].SourceRefs) != 1 {
			t.Fatalf("wrong subset %+v", rows)
		}
		return rows[0]
	}
	ordinary := filter(SearchOptions{FareClass: "cabin for   2", Adults: 2})
	if ordinary.Price != 0 || ordinary.Sources[0].Class != "CABIN FOR 2" || ordinary.Sources[0].Cabin != "" {
		t.Fatalf("inferred private occupancy or fare: %+v", ordinary)
	}
	private := filter(SearchOptions{PrivateCabinForTwo: true, Adults: 2})
	if private.Price != 30 || private.Sources[0].Price != 60 || private.Sources[0].Cabin != "private_for_two" {
		t.Fatalf("incorrect cabin price: %+v", private)
	}
	matched, uncertain := partitionGroundBudget([]models.GroundRoute{ordinary, private, {Provider: "a", PriceProvenance: models.PriceUnavailable}}, 35)
	if len(matched) != 1 || len(uncertain) != 1 || uncertain[0].Sources[0].Class != "CABIN FOR 2" {
		t.Fatalf("budget %+v %+v", matched, uncertain)
	}
	matched, uncertain = partitionGroundBudget([]models.GroundRoute{private}, 25)
	if len(matched)+len(uncertain) != 0 {
		t.Fatal("verified over-budget fare counted")
	}
	if groundTripKey("a", "b", "2027-01-01", SearchOptions{}) == groundTripKey("a", "b", "2027-01-01", SearchOptions{FareClass: "deck"}) {
		t.Fatal("class lost in cache key")
	}
	if _, ok := groundNegKey("a", "b", "2027-01-01", SearchOptions{PrivateCabinForTwo: true}, "12go"); ok {
		t.Fatal("filtered no-service cache")
	}
}

func TestGroundUnverifiedCloneIsolation(t *testing.T) {
	result := &models.GroundSearchResult{BudgetUnverified: []models.GroundRoute{{Sources: []models.PriceSource{{Price: 24}}}}}
	cp := cloneGroundSearchResult(result)
	cp.BudgetUnverified[0].Sources[0].Price = 33
	if result.BudgetUnverified[0].Sources[0].Price != 24 {
		t.Fatal("shared unverified routes changed")
	}
}

func TestGroundExplicitFareBasis(t *testing.T) {
	for _, tc := range []struct{ label, unit, cabin string }{
		{"Cabin for 2", "", ""},
		{"Private Cabin for 2", "", "private_for_two"},
		{"Private Cabin for 2 - per person", "per_person", "private_for_two"},
		{"Private Cabin for 2 (per cabin)", "per_cabin", "private_for_two"},
		{"Shared Dorm per passenger", "per_person", ""},
		{"Family (per group)", "group_total", ""},
	} {
		cabin, unit := models.GroundFareTerms(tc.label)
		if cabin != tc.cabin || unit != tc.unit {
			t.Errorf("label %q returned %s %s", tc.label, cabin, unit)
		}
	}
}

func TestGroundUnpricedAlternativeToExpensiveFare(t *testing.T) {
	q := models.PriceSource{Provider: "12go", Price: 100, PriceBasis: "per_person", Currency: "USD", ComparablePrice: 100, ComparableCurrency: "USD", Provenance: models.PriceLive, SourceRefs: []models.SourceRef{{Source: "12go", ID: "expensive"}}}
	other := q
	other.PriceBasis = "unverified"
	other.SourceRefs = []models.SourceRef{{Source: "12go", ID: "unknown"}}
	rows := models.ResolveGroundSources([]models.GroundRoute{{Provider: "12go", Sources: []models.PriceSource{q, other}}})
	matched, uncertain := partitionGroundBudget(rows, 50)
	if len(matched) != 0 || len(uncertain) != 1 || len(uncertain[0].SourceRefs) != 1 || uncertain[0].SourceRefs[0].ID != "unknown" || uncertain[0].Price != 0 {
		t.Fatalf("lost uncertain option or included over-budget quote %v %v", matched, uncertain)
	}
}
