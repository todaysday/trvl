package mcp

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

func TestCompareProvidersFromSearchCardAndReferences(t *testing.T) {
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	s := NewServer()
	in, out := futureDateAfter(30), futureDateAfter(33)
	refs := []models.SourceRef{{Source: "booking", ID: "42"}}
	params := map[string]any{"category": "hotels", "check_in": in, "check_out": out, "adults": 3, "children_ages": []int{7}, "rooms": 2}
	snap := map[string]any{"name": "Bay Hotel", "location": "Cebu", "address": "22 Main St", "lat": 10.3, "lon": 123.9}
	id := s.saveDetail(map[string]any{"source_refs": refs, "detail_params": params, "search_snapshot": snap})
	if id == "" {
		t.Fatal("could not create search card")
	}
	original := compareNamedStay
	t.Cleanup(func() { compareNamedStay = original })
	calls := 0
	other := 2
	compareNamedStay = func(ctx context.Context, name, city string, o hotels.HotelSearchOptions) ([]models.HotelResult, []models.ProviderStatus, error) {
		calls++
		if sources.ContextKey(ctx) != "expedia" || name != "Bay Hotel" || city != "Cebu" || o.CheckIn != in || o.CheckOut != out || o.Guests != 4 || o.Rooms != 2 || !slices.Equal(o.ChildrenAges, []int{7}) || o.Currency != "USD" || o.MaxPages != 1 {
			t.Errorf("lost scope, name or stay: %s %s %s %+v", sources.ContextKey(ctx), name, city, o)
		}
		return []models.HotelResult{
			{Name: name, Address: "33 Main St", Lat: 10.3, Lon: 123.9},
			{Name: name, Address: "22 Main St", Lat: 10.3, Lon: 123.9, SourceRefs: []models.SourceRef{{Source: "expedia", ID: "ex42"}, {Source: "agoda", ID: "111"}},
				Sources: []models.PriceSource{{Provider: "expedia", BookingURL: "https://www.expedia.com/h42", Price: 85, Currency: "USD"},
					{Provider: "expedia", CheckIn: out, Price: 11, Currency: "USD"}, {Provider: "expedia", Adults: &other, Price: 12, Currency: "USD"},
					{Provider: "agoda", Price: 19, Currency: "USD"}}},
		}, []models.ProviderStatus{{ID: "expedia", Status: models.StatusCheckedHit}}, nil
	}
	for _, args := range []map[string]any{{"detail_id": id}, {"source_refs": refs, "detail_params": params, "comparison_property": snap}} {
		args["compare_providers"] = true
		args["sources"] = []string{"expedia"}
		got := getDetailsRequest(t, s, args, "partial")
		raw, _ := json.Marshal(got["provider_comparison"])
		var c providerComparison
		if err := json.Unmarshal(raw, &c); err != nil || c.Status != "matched" || c.Match != "name_and_address" || len(c.SourceRefs) != 1 || c.SourceRefs[0].ID != "ex42" || len(c.Rates) != 1 || c.Rates[0].LeadInPrice != 85 || c.Rates[0].Group != 0 || c.Coverage["expedia"] != models.StatusCheckedHit {
			t.Fatalf("comparison: %s, err %v", raw, err)
		}
	}
	for _, args := range []map[string]any{{"detail_id": id, "compare_providers": "yes"}, {"detail_id": id, "compare_providers": true, "comparison_property": snap}, {"source_refs": refs, "compare_providers": true, "comparison_property": snap}, {"source_refs": refs, "detail_params": params, "compare_providers": true}} {
		if _, _, failed := callTool(t, s, "get_details", args); !failed {
			t.Errorf("accepted invalid request %+v", args)
		}
	}
	if calls != 2 {
		t.Errorf("unexpected number of comparison searches: %d", calls)
	}
}

func TestCompareProvidersRejectsAmbiguousIdentity(t *testing.T) {
	original := compareNamedStay
	t.Cleanup(func() { compareNamedStay = original })
	h := models.HotelResult{Name: "Seaview", Lat: 10, Lon: 120}
	var rows []models.HotelResult
	compareNamedStay = func(context.Context, string, string, hotels.HotelSearchOptions) ([]models.HotelResult, []models.ProviderStatus, error) {
		return rows, nil, nil
	}
	body := map[string]any{"search_snapshot": map[string]any{"name": h.Name, "location": "Manila", "lat": h.Lat, "lon": h.Lon}}
	for _, tc := range []struct {
		matches []models.HotelResult
		want    string
	}{
		{[]models.HotelResult{h, h}, "ambiguous"},
		{[]models.HotelResult{{Name: h.Name, Lat: 10, Lon: 120.01}, {Name: h.Name}, {Name: h.Name, Lat: 10, Lon: 120, PropertyType: "apartment"}}, "no_identity_match"},
		{[]models.HotelResult{h}, "matched"},
	} {
		rows = tc.matches
		c, err := compareProperty(context.Background(), nil, body, nil, nil)
		if err != nil || c.Status != tc.want {
			t.Fatalf("got %+v %v, want %s", c, err, tc.want)
		}
	}
}

func TestCompareProvidersOnlyGroupsEquivalentTerms(t *testing.T) {
	yes, no := true, false
	q := models.RoomInventoryQuote{Source: "google_hotels", Provider: "Agoda", ProviderRoomName: "Double", Board: "room only", BreakfastIncluded: &no, Refundable: &yes, FreeCancellation: &yes, CancellationPolicy: "free until 1 May", Currency: "USD", TotalPrice: 100, PriceBasis: models.PriceBasisTaxInclusiveTotal, PriceConfidence: models.PriceConfidenceVerified, PriceScope: "entire_party", TaxesFeesIncluded: &yes, OccupancyAdults: 2, Rooms: 1}
	var c providerComparison
	for i := range 13 {
		r := q
		r.Provider = "Example"
		switch i {
		case 0:
			r.Provider = q.Provider
		case 1:
			r.Provider = "Agoda.com"
		case 2:
			r.FreeCancellation = &no
		case 3:
			r.BreakfastIncluded = nil
		case 4:
			r.OccupancyAdults = 1
		case 5:
			r.TaxesFeesIncluded = nil
		case 6:
			r.Freshness = "stale"
		case 7:
			r.ExpiresAt = time.Now().Add(-time.Hour)
		case 8:
			r.PriceBasis = models.PriceBasisLeadIn
		case 9:
			r.Currency = "EUR"
		case 10:
			r.TotalPrice = 110
		case 11:
			r.MatchConfidence = models.RoomInventoryMatchSimilar
		case 12:
			r.MatchConfidence = models.RoomInventoryMatchPropertyLevelOnly
		}
		c.addRate(context.Background(), r, "room")
	}
	c.groupRates(nil)
	if len(c.Rates) != 13 {
		t.Fatal("lost rates")
	}
	for i, r := range c.Rates {
		if (r.Group == 1) != (i == 0 || i == 10) {
			t.Errorf("unexpected group %d for rate %d", r.Group, i)
		}
	}
	var unknown providerComparison
	q.FreeCancellation, q.CancellationPolicy = nil, "see conditions"
	for _, seller := range []string{"Agoda", "Example"} {
		q.Provider = seller
		unknown.addRate(context.Background(), q, "room")
	}
	unknown.groupRates(nil)
	if len(unknown.Rates) != 2 || unknown.Rates[0].Group != 0 || unknown.Rates[1].Group != 0 {
		t.Fatal("missing cancellation terms do not establish equivalence")
	}
}

func TestCompareProvidersRefreshesScopedCombinedLinkOnce(t *testing.T) {
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	oldSearch, oldDetails := compareNamedStay, sourceHotelDetailsFunc
	t.Cleanup(func() { compareNamedStay, sourceHotelDetailsFunc = oldSearch, oldDetails })
	in, out := futureDateAfter(30), futureDateAfter(32)
	link := "https://www.hotelscombined.com/hotels/Grand,City-p1-h321-details/" + in + "/" + out + "/2adults?fs=providers%3D~Agoda.com"
	ref := models.SourceRef{Source: "hotelscombined", Namespace: "hotelscombined_hotel", ID: "321", URL: link}
	args := map[string]any{"source_ref": ref, "compare_providers": true, "comparison_property": map[string]any{"name": "Grand", "location": "Cebu", "address": "22 Main Street"}, "check_in": in, "check_out": out}
	searches, details := 0, 0
	compareNamedStay = func(ctx context.Context, name, city string, opts hotels.HotelSearchOptions) ([]models.HotelResult, []models.ProviderStatus, error) {
		searches++
		if !slices.Equal(opts.Sources, []string{"expedia"}) || sources.ContextKey(ctx) != "expedia" {
			t.Errorf("widened search %v", opts.Sources)
		}
		return []models.HotelResult{{Name: "Grand", Address: "22 Main Street"}}, nil, nil
	}
	status := "observed"
	sourceHotelDetailsFunc = func(ctx context.Context, source, kind string, params map[string]any) (any, error) {
		details++
		if source != "hotelscombined" || params["url"] != link || sources.ContextKey(ctx) != "hotelscombined" {
			t.Errorf("dropped filter: %s %+v", source, params)
		}
		return map[string]any{"search_offers_status": status, "search_offers": []models.PriceSource{
			{Provider: source, Seller: "Agoda", NightlyPrice: 100, Currency: "USD", CheckIn: in, CheckOut: out},
			{Provider: source, Seller: "Other", NightlyPrice: 55, Currency: "USD", Availability: "partial_stay"},
		}}, nil
	}
	s := NewServer()
	for i, tc := range []struct {
		scope           []string
		state, expected string
		rates           int
	}{
		{[]string{"hotelscombined"}, "observed", "ok", 1},
		{[]string{"hotelscombined", "expedia"}, "cached", "ok", 1},
		{[]string{"hotelscombined"}, "stale_if_error", "partial", 0},
	} {
		args["sources"] = tc.scope
		status = tc.state
		got := getDetailsRequest(t, s, args, tc.expected)
		raw, _ := json.Marshal(got["provider_comparison"])
		var c providerComparison
		if err := json.Unmarshal(raw, &c); err != nil || len(c.Rates) != tc.rates || c.Coverage["hotelscombined"] != tc.state || details != i+1 {
			t.Fatalf("bad HC comparison: %s, details=%d, error=%v", raw, details, err)
		}
		if tc.rates > 0 && (c.Rates[0].Provider != "Agoda" || c.Rates[0].Origin != status) {
			t.Fatalf("wrong scoped offer: %s", raw)
		}
	}
	if searches != 1 {
		t.Fatalf("expected only the additional channel to be searched: %d", searches)
	}
}
