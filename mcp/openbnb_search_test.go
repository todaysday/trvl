package mcp

import (
	"context"
	"encoding/json"
	"maps"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

func openBNBSearchArgs(extra map[string]any) map[string]any {
	args := map[string]any{
		"location": "Suva", "check_in": "2031-01-02", "check_out": "2031-01-18",
		"sources": []any{"openbnb"},
	}
	maps.Copy(args, extra)
	return args
}

func TestOpenBNBExtendedSearchArguments(t *testing.T) {
	args := openBNBSearchArgs(map[string]any{
		"adults": 2, "children_ages": []any{7.0}, "infants": 1.0, "pets": 2,
		"ne_lat": 0, "sw_lat": -18.0, "ne_lng": -179.5, "sw_lng": 177, "place_id": "xyz",
		"host_languages": []any{"EN", "fil", "en", "sgn"}, "min_review_count": 13,
		"guest_favorite": true, "private_bathroom": true, "luxe": true,
		"date_flexibility_days": 14, "discover_partial_stays": true, "min_partial_nights": 3,
		"max_partial_searches": 8, "max_total_price": 0,
		"sort": "total_price", "sort_order": "DESC", "max_pages": 4, "target_results": 52,
	})
	req, err := buildHotelSearchRequest(normalizeAccommodationSearchArgs(args))
	if err != nil {
		t.Fatal(err)
	}
	o := req.Options
	if o.Guests != 3 || !slices.Equal(o.ChildrenAges, []int{7}) || o.Infants != 1 || o.Pets != 2 {
		t.Fatalf("incorrect occupancy %+v", o)
	}
	if o.NELat == nil || *o.NELat != 0 || *o.SWLat != -18 || *o.NELng != -179.5 || *o.SWLng != 177 || o.PlaceID != "xyz" || o.MaxDistanceKm != 0 {
		t.Fatalf("incorrect map bounds %+v", o)
	}
	if !slices.Equal(o.HostLanguages, []string{"en", "fil", "sgn"}) || !o.GuestFavorite || !o.PrivateBathroom || !o.Luxe || o.MinReviewCount != 13 {
		t.Fatalf("lost listing filters %+v", o)
	}
	if o.DateFlexibilityDays != 14 || !o.DiscoverPartialStays || o.MinPartialNights != 3 || o.MaxPartialSearches != 8 || o.MaxTotalPrice == nil || *o.MaxTotalPrice != 0 {
		t.Fatalf("lost date or price settings %+v", o)
	}
	if o.Sort != "total_price" || o.SortOrder != "desc" || o.MaxPages != 4 || o.TargetResults != 52 {
		t.Fatalf("lost pagination or sort %+v", o)
	}
}

func TestOpenBNBExplicitSearchControls(t *testing.T) {
	for _, sort := range []string{"nightly_price", "total_price", "review_count", "nights_covered", "rating", "price", "expensive"} {
		for _, direction := range []string{"asc", "desc"} {
			req, err := buildHotelSearchRequest(openBNBSearchArgs(map[string]any{"sort": sort, "sort_order": direction, "cursor": "c2"}))
			if err != nil || req.Options.SortOrder != direction || req.Options.Cursor != "c2" || req.Options.TargetResults != 0 {
				t.Fatalf("%s %s: %+v %v", sort, direction, req, err)
			}
		}
	}
	for _, days := range []int{0, 1, 2, 3, 7, 14} {
		req, err := buildHotelSearchRequest(openBNBSearchArgs(map[string]any{
			"date_flexibility_days": days, "max_distance": 5, "place_id": "abc",
			"cursor": "c1", "target_results": 1, "max_pages": 2,
		}))
		if err != nil || req.Options.DateFlexibilityDays != days || req.Options.MaxDistanceKm != 5 || req.Options.MaxPages != 2 {
			t.Fatalf("%d days: %+v %v", days, req, err)
		}
	}
	ordinary, err := buildHotelSearchRequest(openBNBSearchArgs(map[string]any{
		"sources": []string{"openbnb", "hotelscombined"}, "place_id": "abc",
	}))
	if err != nil || ordinary.Options.MaxDistanceKm != hotels.DefaultMaxDistanceKm || ordinary.Options.MaxTotalPrice != nil || ordinary.Options.DiscoverPartialStays {
		t.Fatalf("changed mixed-provider defaults: %+v %v", ordinary, err)
	}
}

func TestOpenBNBInvalidSearchArguments(t *testing.T) {
	for _, extra := range []map[string]any{
		{"ne_lat": 0}, {"ne_lat": 45, "sw_lat": 46, "ne_lng": 0, "sw_lng": 1},
		{"ne_lat": 45, "sw_lat": 30, "ne_lng": -181, "sw_lng": 1},
		{"sw_lat": math.NaN()}, {"place_id": "\nfoo"}, {"cursor": ""}, {"cursor": strings.Repeat("x", 8193)},
		{"cursor": "c2", "sources": []string{"google_hotels", "openbnb"}},
		{"cursor": "c2", "max_pages": 2}, {"cursor": "c2", "discover_partial_stays": true},
		{"target_results": 101}, {"target_results": 0}, {"max_pages": 6}, {"max_pages": 1.5},
		{"date_flexibility_days": 5}, {"date_flexibility_days": 1.5},
		{"min_partial_nights": 2}, {"max_partial_searches": 4}, {"max_partial_searches": 9, "discover_partial_stays": true},
		{"min_partial_nights": 0, "discover_partial_stays": true}, {"guest_favorite": "yes"}, {"luxe": 1},
		{"host_languages": []any{"en", 4}}, {"host_languages": []string{"xx"}}, {"host_languages": "es"},
		{"min_review_count": -1}, {"min_review_count": 2.7}, {"max_total_price": -0.5},
		{"max_total_price": math.Inf(1)}, {"infants": -1}, {"pets": "one"},
		{"sort_order": "desc"}, {"sort": "rating", "sort_order": "other"}, {"sort": "recommended", "sort_order": "desc"},
	} {
		if _, err := buildHotelSearchRequest(openBNBSearchArgs(extra)); err == nil {
			t.Errorf("accepted invalid input %.150v", extra)
		}
	}
}

func TestOpenBNBFilterCatalogAndAmenityDescriptions(t *testing.T) {
	s := NewServer()
	out := travelCatalog(t, s, "list_filters", map[string]any{"provider": "openbnb"})
	for _, key := range strings.Fields("place_id ne_lat ne_lng sw_lat sw_lng infants pets guest_favorite luxe private_bathroom min_review_count host_languages cursor target_results max_pages max_total_price sort sort_order date_flexibility_days discover_partial_stays min_partial_nights max_partial_searches") {
		if !slices.Contains(out.BySource["openbnb"], key) {
			t.Errorf("missing filter %q", key)
		}
		for _, tool := range []string{"search_hotels", "search_accommodations", "search_hotels_with_details"} {
			if s.toolDefs[tool].InputSchema.Properties[key].Type == "" {
				t.Errorf("%s lacks %q", tool, key)
			}
		}
	}
	for _, provider := range []string{"openbnb", "pricewin"} {
		_, data, err := s.sourceCatalog(context.Background(), "list_amenities", map[string]any{"provider": provider})
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		var catalog struct {
			Usage   string                                      `json:"usage"`
			Details map[string]map[string]sources.AmenityFilter `json:"details_by_source"`
		}
		if err := json.Unmarshal(raw, &catalog); err != nil {
			t.Fatal(err)
		}
		if provider != "openbnb" {
			if catalog.Details["openbnb"] != nil || catalog.Usage != "" {
				t.Error("OpenBNB details leaked outside provider scope")
			}
			continue
		}
		if !strings.Contains(catalog.Usage, "get_details") || len(catalog.Details[provider]) != 37 {
			t.Fatalf("incomplete catalog: %+v", catalog)
		}
		for _, key := range sources.ListAmenities(provider) {
			entry := catalog.Details[provider][key]
			if entry.Label == "" || entry.Description == "" || sources.AmenityCode(provider, key) != key {
				t.Errorf("missing amenity or search code: %s", key)
			}
		}
	}
}
