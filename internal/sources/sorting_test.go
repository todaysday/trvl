package sources

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestNormalizeHotelSort(t *testing.T) {
	for _, tc := range []struct{ sort, order, wantSort, wantOrder string }{
		{"", "", "cheapest", "asc"},
		{" CHEAPEST ", " DESC ", "cheapest", "desc"},
		{"price", "desc", "price", "desc"},
		{"expensive", "", "price", "desc"},
		{"nightly_price", "", "nightly_price", "asc"},
		{"total_price", "desc", "total_price", "desc"},
		{"rating", "", "rating", "desc"},
		{"recent", "", "newest", "desc"},
		{"recommended", "", "recommended", ""},
		{"unrecognized", "sideways", "unrecognized", "sideways"},
	} {
		sort, order := NormalizeHotelSort(tc.sort, tc.order)
		if sort != tc.wantSort || order != tc.wantOrder {
			t.Errorf("%q/%q: got %q/%q, want %q/%q", tc.sort, tc.order, sort, order, tc.wantSort, tc.wantOrder)
		}
	}
}

func TestHotelOrderingStatesNativeDirectionAndPriceBasis(t *testing.T) {
	t.Setenv("ANYPLACE_BUILD_ID", "")
	for _, tc := range []struct {
		source, sort, order, scope, sourceOrder, basis string
	}{
		{"flatio", "newest", "", OrderingUpstreamBeforePagination, "newest", ""},
		{"spotahome", "recent", "", OrderingUpstreamBeforePagination, "recentlyListed", ""},
		{"flatio", "recommended", "", OrderingUpstreamBeforePagination, "recommended", ""},
		{"spotahome", "recommended", "", OrderingUpstreamBeforePagination, "bestMatch", ""},
		{"uniplaces", "price", "desc", OrderingUpstreamBeforePagination, "price_desc", "advertised_monthly_rent"},
		{"hotelscombined", "price", "desc", OrderingUpstreamBeforePagination, "price_b", "displayed_nightly_price"},
		{"booking", "nightly_price", "asc", OrderingUpstreamBeforePagination, "price", "source_advertised_price"},
		{"anyplace", "price", "asc", OrderingUpstreamBeforePagination, "low_to_high", "monthly_rent_before_fees"},
		{"housinganywhere", "price", "desc", OrderingFetchedResults, "highToLow", "advertised_minimum_monthly_rent"},
		{"flatio", "price", "desc", OrderingFetchedResults, "", ""},
		{"spotahome", "price", "desc", OrderingFetchedResults, "", ""},
		{"booking", "rating", "asc", OrderingFetchedResults, "", ""},
		{"google_hotels", "review_count", "asc", OrderingFetchedResults, "", ""},
		{"hotelscombined", "distance", "desc", OrderingFetchedResults, "", ""},
		{"flatio", "newest", "asc", OrderingFetchedResults, "", ""},
		{"anyplace", "unknown", "", OrderingFetchedResults, "", ""},
		{"agoda", "unknown", "", OrderingFetchedResults, "", ""},
		{"agoda", "expensive", "asc", OrderingUpstreamBeforePagination, "Price/Asc", "source_advertised_price"},
		{"google_hotels", "ratings", "desc", OrderingFetchedResults, "", ""},
		{"uniplaces", "price", "sideways", OrderingFetchedResults, "", ""},
	} {
		got := HotelOrderingFor(tc.source, tc.sort, tc.order, HotelOrderingContext{Dated: true})
		if got.Scope != tc.scope || got.SourceOrder != tc.sourceOrder || got.SourcePriceBasis != tc.basis {
			t.Errorf("%s %s/%s: %+v", tc.source, tc.sort, tc.order, got)
		}
	}
}

func TestHotelTotalPriceKeepsNativePreselectionQualified(t *testing.T) {
	for _, source := range []string{"booking", "agoda", "google_hotels", "hotelscombined", "uniplaces", "landing", "flatio", "spotahome"} {
		got := HotelOrderingFor(source, "total_price", "asc", HotelOrderingContext{Dated: true, GoogleRPC: true})
		if got.Sort != "total_price" || got.Scope != OrderingFetchedResults || got.SourceOrder == "" || got.SourcePriceBasis == "" ||
			!slices.Contains(got.Limitations, "native_price_is_not_complete_stay_total") {
			t.Errorf("%s overstated complete-stay price ranking: %+v", source, got)
		}
	}
}

func TestHousingAnywhereOrderingRequiresRouteContext(t *testing.T) {
	unknown := HotelOrderingFor("housinganywhere", "newest", "")
	if unknown.Scope != OrderingFetchedResults || unknown.SourceOrder != "" {
		t.Fatalf("unknown route claimed an upstream request: %+v", unknown)
	}
	undated := HotelOrderingFor("housinganywhere", "price", "desc", HotelOrderingContext{})
	if undated.Scope != OrderingFetchedResults || undated.SourceOrder != "production_listings_price_high_to_low" ||
		!slices.Contains(undated.Limitations, "native_price_uses_advertised_minimum_not_selected_date_rent") {
		t.Fatalf("undated route or price basis overstated: %+v", undated)
	}
	dated := HotelOrderingFor("housinganywhere", "newest", "", HotelOrderingContext{Dated: true})
	if dated.Scope != OrderingUpstreamBeforePagination || dated.SourceOrder != "mostRecent" {
		t.Fatalf("dated native recency omitted: %+v", dated)
	}
}

func TestHotelOrderingDoesNotClaimUnsupportedSourceContracts(t *testing.T) {
	for _, source := range []string{"blueground", "wunderflats", "trivago", "openbnb", "unknown_source"} {
		cap := HotelSortCapabilities(source)
		if len(cap.UpstreamOrders) != 0 || cap.FallbackScope != OrderingFetchedResults || len(cap.Limitations) == 0 {
			t.Errorf("%s advertised a native contract: %+v", source, cap)
		}
		got := HotelOrderingFor(source, "price", "asc")
		if got.Scope != OrderingFetchedResults || got.SourceOrder != "" || len(got.Limitations) == 0 {
			t.Errorf("%s overstated ranking: %+v", source, got)
		}
		data, err := json.Marshal(cap)
		if err != nil || !strings.Contains(string(data), `"upstream_orders":[]`) {
			t.Errorf("%s missing explicit empty contract in JSON: %s (%v)", source, data, err)
		}
	}
}

func TestGoogleOrderingDoesNotInferActualSearchScope(t *testing.T) {
	if cap := HotelSortCapabilities("google_hotels"); len(cap.UpstreamOrders) != 5 {
		t.Fatalf("known conditional native controls missing: %+v", cap)
	}
	got := HotelOrderingFor("google_hotels", "price", "asc")
	if got.Scope != OrderingFetchedResults || got.SourceOrder != "" || !slices.Contains(got.Limitations, "source_search_scope_not_confirmed") {
		t.Fatalf("area discovery was inferred for a potentially by-name query: %+v", got)
	}
}

func TestImplicitSourceDefaultsRequestPricePreselection(t *testing.T) {
	for _, source := range []string{"booking", "hotelscombined", "uniplaces", "landing", "housinganywhere", "agoda", "anyplace", "flatio", "spotahome", "google_hotels"} {
		got := HotelOrderingFor(source, "", "", HotelOrderingContext{Dated: true, GoogleRPC: true})
		if got.SourceOrder == "" || got.SortOrder != "asc" {
			t.Errorf("%s implicit default omitted native price: %+v", source, got)
		}
	}
}

func TestAnyplaceLegacyOrderingIsNotAdvertisedAsNative(t *testing.T) {
	t.Setenv("ANYPLACE_BUILD_ID", "explicit-legacy-build")
	cap := HotelSortCapabilities("anyplace")
	got := HotelOrderingFor("anyplace", "price", "asc")
	if len(cap.UpstreamOrders) != 0 || got.Scope != OrderingFetchedResults || got.SourceOrder != "" ||
		!slices.Contains(got.Limitations, "legacy_build_id_route_has_no_native_sort") {
		t.Fatalf("legacy data route was presented as a native ordered search: cap=%+v result=%+v", cap, got)
	}
}

func TestUnsupportedRecencyDoesNotClaimLocalComparableOrder(t *testing.T) {
	for _, sort := range []string{"newest", "recent", "popularity"} {
		got := HotelOrderingFor("wunderflats", sort, "")
		if got.Scope != OrderingFetchedResults || !slices.Contains(got.Limitations, "requested_order_not_comparable_locally_source_order_preserved") {
			t.Errorf("unavailable source timestamp/score was implied: %+v", got)
		}
	}
}

func TestHotelSortingCapabilitiesAreIndependentValues(t *testing.T) {
	cap := HotelSortCapabilities("flatio")
	cap.UpstreamOrders[0].SourceOrder = "mutated"
	cap.Limitations[0] = "mutated"
	next := HotelSortCapabilities("flatio")
	if next.UpstreamOrders[0].SourceOrder != "cheapest" || next.Limitations[0] != "no_native_descending_price" {
		t.Fatalf("caller mutated subsequent catalog results: %+v", next)
	}
}
