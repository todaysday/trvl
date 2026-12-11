package hotels

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"golang.org/x/time/rate"
)

func anyplaceTestNativeNode(id, city string, price float64) map[string]any {
	return map[string]any{
		"id": id, "slug": "apartment-" + id, "name": "Apartment " + id, "city": map[string]any{"slug": city},
		"currency": map[string]any{"code": "USD"}, "minimumStay": 30, "maximumStay": 365, "propertyType": "furnished_apartment", "petsAllowed": true,
		"rooms": []any{map[string]any{"id": "room-" + id, "available": true, "rent": price, "occupancyLimit": 3,
			"numberOfBedrooms": 2, "numberOfBathrooms": 2, "numberOfBeds": 2, "basePrice": map[string]any{"baseMonthlyRate": price - 200, "currency": "USD"}}},
	}
}

func TestAnyplaceNativeDatesFiltersAndRealCursor(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body struct{ Variables map[string]any }
		if r.Method != http.MethodPost || r.URL.Path != "/api/graphql" || json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Fatalf("unexpected search request %v", r.URL)
		}
		v, f := body.Variables, rentalMap(body.Variables["filter"])
		if v["moveInDate"] != "2027-03-01" || v["moveOutDate"] != "2027-04-01" || v["guests"] != float64(3) ||
			f["guests"] != float64(3) || f["orderBy"] != "low_to_high" || f["bedrooms"] != nil ||
			!slices.Equal(f["rules"].([]any), []any{float64(12)}) || !slices.Equal(f["unitAmenities"].([]any), []any{float64(88)}) {
			t.Errorf("native date/filter semantics lost: %v", v)
		}
		if calls == 2 && v["after"] != "cursor1" {
			t.Errorf("did not use source cursor: %v", v)
		}
		var nodes []any
		if calls == 1 {
			// A low advertised price with insufficient bedrooms must not stop
			// the scan before the next source page.
			node := anyplaceTestNativeNode("1", "san-francisco", 1000)
			rentalMap(node["rooms"].([]any)[0])["numberOfBedrooms"] = 1
			nodes = []any{node}
		} else {
			nodes = []any{anyplaceTestNativeNode("2", "san-francisco", 2000)}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"search": map[string]any{
			"results":                 map[string]any{"nodes": nodes, "totalCount": 2, "pageInfo": map[string]any{"hasNextPage": calls == 1, "endCursor": "cursor1"}},
			"resultsInDifferentDates": map[string]any{"nodes": []any{anyplaceTestNativeNode("unrelated", "san-francisco", 1)}},
		}}})
	}))
	t.Cleanup(srv.Close)
	base, limiter := anyplaceBaseURL, anyplaceLimiter
	anyplaceBaseURL, anyplaceLimiter = srv.URL, rate.NewLimiter(rate.Inf, 1)
	t.Cleanup(func() { anyplaceBaseURL, anyplaceLimiter = base, limiter })
	coverage := &hotelPageCoverage{}
	rows, err := searchAnyplaceNative(t.Context(), "san-francisco", HotelSearchOptions{
		CheckIn: "2027-03-01", CheckOut: "2027-03-23", StayTerm: StayAuto, Guests: 2, Infants: 1, Pets: 1,
		MinBedrooms: 2, RoomType: "entire_home", Amenities: []string{"in_unit_laundry"}, Sort: "total_price", MaxPages: 2, pageCoverage: coverage,
	})
	if err != nil || len(rows) != 1 || rows[0].HotelID != "2" || rows[0].Price != 2000 || calls != 2 || coverage.reason != "" {
		t.Fatalf("incorrect cursor, alternative-date result or monthly units: rows=%v calls=%d reason=%s err=%v", rows, calls, coverage.reason, err)
	}
}

func TestAnyplaceNativeDoesNotInventCurrencyOrAvailability(t *testing.T) {
	opts := HotelSearchOptions{CheckIn: "2027-03-01", CheckOut: "2027-04-01", Guests: 2}
	for _, change := range []func(map[string]any){
		func(n map[string]any) { n["currency"] = map[string]any{} },
		func(n map[string]any) { rentalMap(n["rooms"].([]any)[0])["available"] = false },
		func(n map[string]any) { delete(rentalMap(n["rooms"].([]any)[0]), "available") },
		func(n map[string]any) { rentalPath(n["rooms"].([]any)[0], "basePrice")["currency"] = "EUR" },
	} {
		node := anyplaceTestNativeNode("1", "san-francisco", 1000)
		change(node)
		if _, ok := anyplaceNativeRow(node, "san-francisco", opts); ok {
			t.Errorf("accepted unavailable property or unverifiable currency: %v", node)
		}
	}
}

func TestAnyplaceRecommendedUsesSourceTopPicks(t *testing.T) {
	for _, tc := range []struct{ order, source string }{{"recommended", "top_picks"}, {"", "low_to_high"}, {"total_price", "low_to_high"}} {
		filter := anyplaceNativeFilter("san-francisco", HotelSearchOptions{Sort: tc.order})
		if filter["orderBy"] != tc.source {
			t.Errorf("%s mapped to %v instead of %s", tc.order, filter["orderBy"], tc.source)
		}
	}
}
