package ground

import (
	"context"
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
		matches, _ := selectGroundFares([]models.GroundRoute{rows[0].Clone()}, opts)
		rows := models.ResolveGroundSources(matches)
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

func TestGroundFerryLegMinimaKeepCompatibleUnits(t *testing.T) {
	first := ferryhopperSegment{Accommodations: []ferryhopperAccommodation{
		{Name: "Private cabin for 2 (per cabin)", PriceCents: 1800},
		{Type: "Family per group", PriceCents: 2000},
		{Name: "Deck", PriceCents: 2900},
	}}
	second := ferryhopperSegment{Accommodations: []ferryhopperAccommodation{{Name: "Seat per passenger", PriceCents: 1000}}}
	routes := func() []models.GroundRoute {
		return ferryhopperBuildRoutes([]ferryhopperItinerary{{Segments: []ferryhopperSegment{first, second}}})
	}
	route := routes()[0]
	parts := route.Sources[0].SegmentSources
	if route.Price != 39 || route.PriceProvenance != models.PriceEstimated || len(parts) != 4 ||
		parts[0].PriceBasis != "per_cabin" || parts[1].PriceBasis != "group_total" || parts[0].Price != 18 {
		t.Fatalf("mixed segment units: %+v", route)
	}
	first.Accommodations = first.Accommodations[:2]
	route = models.ResolveGroundSources(routes())[0]
	if route.Price != 0 || route.PriceProvenance != models.PriceUnavailable || len(route.Sources[0].SegmentSources) != 3 {
		t.Fatalf("invented multi-leg fare: %+v", route)
	}
	direct := ferryhopperBuildRoutes([]ferryhopperItinerary{{Segments: []ferryhopperSegment{first}}})[0]
	if direct.Price != 0 || len(direct.Sources) != 2 || direct.Sources[0].Price != 18 || direct.Sources[0].Provenance != models.PriceLive || direct.Sources[0].Cabin != "private_for_two" {
		t.Fatalf("lost direct cabin quotes: %+v", direct)
	}
}

func TestTwelveGoCabinCandidatesStaySeparate(t *testing.T) {
	q := models.PriceSource{Provider: "12go", Class: " Cabin  FOR  2 ", SeatsLeft: new(2), Price: 30, Currency: "USD", PriceBasis: "per_person", ComparablePrice: 30, ComparableCurrency: "USD", Provenance: models.PriceLive, SourceRefs: []models.SourceRef{{Source: "12go", ID: "generic"}}}
	confirmed := q
	confirmed.Class, confirmed.Cabin, confirmed.Price, confirmed.ComparablePrice = "Private cabin for 2", "private_for_two", 60, 60
	confirmed.SourceRefs = []models.SourceRef{{Source: "12go", ID: "private"}}
	row := models.GroundRoute{Type: "ferry", Provider: "12go", Sources: []models.PriceSource{confirmed, q}, SourceRefs: models.MergeSourceRefs(q.SourceRefs, confirmed.SourceRefs)}
	opts := SearchOptions{PrivateCabinForTwo: true, Adults: 2}
	matches, candidates := selectGroundFares([]models.GroundRoute{row}, opts)
	matches = models.ResolveGroundSources(matches)
	if len(matches) != 1 || len(matches[0].Sources) != 1 || matches[0].Price != 60 || len(matches[0].SourceRefs) != 1 || matches[0].SourceRefs[0].ID != "private" {
		t.Fatalf("candidate changed matched price or references: %+v", matches)
	}
	if len(candidates) != 1 || len(candidates[0].Sources) != 1 || candidates[0].Price != 30 || len(candidates[0].SourceRefs) != 1 || candidates[0].SourceRefs[0].ID != "generic" {
		t.Fatalf("wrong candidate: %+v", candidates)
	}
	got := candidates[0].Sources[0]
	if got.Cabin != "" || got.MatchesRequest == nil || *got.MatchesRequest || len(got.Warnings) == 0 || len(row.Sources[1].Warnings) > 0 {
		t.Fatalf("privacy unresolved: %+v", got)
	}
	for _, tc := range []struct {
		name string
		edit func(*models.GroundRoute, *models.PriceSource, *SearchOptions)
		want int
	}{
		{"word", func(_ *models.GroundRoute, q *models.PriceSource, _ *SearchOptions) { q.Class = "Cabin for TWO" }, 1},
		{"strict class", func(_ *models.GroundRoute, _ *models.PriceSource, o *SearchOptions) { o.FareClass = "Tourist" }, 0},
		{"ordinary class", func(_ *models.GroundRoute, _ *models.PriceSource, o *SearchOptions) {
			o.PrivateCabinForTwo = false
			o.FareClass = "Cabin for 2"
		}, 0},
		{"shared", func(_ *models.GroundRoute, q *models.PriceSource, _ *SearchOptions) { q.Class = "Cabin for two shared" }, 0},
		{"sold", func(_ *models.GroundRoute, q *models.PriceSource, _ *SearchOptions) { q.SeatsLeft = new(1) }, 0},
		{"other source", func(_ *models.GroundRoute, q *models.PriceSource, _ *SearchOptions) { q.Provider = "other" }, 0},
		{"mixed", func(r *models.GroundRoute, _ *models.PriceSource, _ *SearchOptions) { r.Type = "mixed" }, 0},
		{"within", func(_ *models.GroundRoute, _ *models.PriceSource, o *SearchOptions) { o.MaxPrice = 30 }, 1},
		{"above", func(_ *models.GroundRoute, _ *models.PriceSource, o *SearchOptions) { o.MaxPrice = 29 }, 0},
		{"unknown budget", func(_ *models.GroundRoute, q *models.PriceSource, o *SearchOptions) {
			q.PriceBasis = "unverified"
			o.MaxPrice = 40
		}, 0},
		{"unknown unit", func(_ *models.GroundRoute, q *models.PriceSource, _ *SearchOptions) { q.PriceBasis = "unverified" }, 1},
	} {
		r, o := row.Clone(), opts
		tc.edit(&r, &r.Sources[1], &o)
		_, got := selectGroundFares([]models.GroundRoute{r}, o)
		if len(got) != tc.want {
			t.Errorf("%s: got %d candidates, want %d", tc.name, len(got), tc.want)
		}
	}
}

func TestTwelveGoUnverifiedCabinRoundTrip(t *testing.T) {
	opts := SearchOptions{Adults: 2, PrivateCabinForTwo: true, SearchOverride: func(_ context.Context, _, _, _ string, _ SearchOptions) (*models.GroundSearchResult, error) {
		return &models.GroundSearchResult{CabinUnverified: []models.GroundRoute{{Provider: "12go"}}}, nil
	}}
	got, err := searchRoundTripByName(context.Background(), "Batangas", "Caticlan", "2027-01-12", "2027-01-20", opts)
	if err != nil || got.Success || got.Count != 0 || len(got.CabinUnverified) != 2 || got.CabinUnverified[0].Direction != "outbound" || got.CabinUnverified[1].Direction != "inbound" {
		t.Fatalf("unverified cabin directions: %+v %v", got, err)
	}
}
