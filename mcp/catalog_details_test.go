package mcp

import (
	"slices"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

func TestCatalogDetailsDistinguishDirectReadsFromSnapshots(t *testing.T) {
	s := NewServer()
	for _, tc := range []struct {
		category, source, lookup, data string
	}{
		{"hotels", "openbnb", "property", "dated_quote"},
		{"hotels", "wunderflats", "property", "property"},
		{"hotels", "agoda", "property", "photos"},
		{"hotels", "trivago", "snapshot_only", ""},
		{"hotels", "pricewin", "property", "seller_quotes"},
		{"flights", "pricewin", "fare_recheck", "seller_fare"},
		{"ground", "transitous", "trip", "schedule"},
		{"ground", "12go", "fare_recheck", "class_fares"},
		{"cars", "skyscanner", "snapshot_only", ""},
	} {
		rows := travelCatalog(t, s, "providers_list", map[string]any{"category": tc.category, "provider": tc.source}).Sources
		if len(rows) != 1 || rows[0].Details.Lookup != tc.lookup || tc.data != "" && !slices.Contains(rows[0].Details.Data, tc.data) {
			t.Fatalf("%s.%s details are not discoverable: %+v", tc.category, tc.source, rows)
		}
		if tc.lookup == "snapshot_only" && len(rows[0].Details.Data) != 0 {
			t.Fatalf("snapshot source advertises live data: %+v", rows[0])
		}
	}
}

func TestCatalogRentalQuoteSupportMatchesDispatcher(t *testing.T) {
	for _, source := range []string{"anyplace", "blueground", "flatio", "housinganywhere", "landing", "spotahome", "uniplaces", "wunderflats"} {
		capabilities := sourceDetailCapabilities(sources.Hotels, source)
		if capabilities.Lookup != "property" || slices.Contains(capabilities.Data, "dated_quote") != hotels.RentalQuoteSupported(source) {
			t.Errorf("%s advertises a different quote capability from its dispatcher: %+v", source, capabilities)
		}
	}
}

func TestCatalogMonthlyNativeFilters(t *testing.T) {
	s := NewServer()
	for source, fields := range map[string][]string{
		"housinganywhere": {"check_in", "check_out", "room_type", "min_bedrooms", "sort", "amenities"},
		"uniplaces":       {"check_in", "check_out", "guests", "room_type", "sort", "max_pages", "amenities"},
		"blueground":      {"check_in", "check_out", "min_bedrooms", "amenities"},
		"landing":         {"check_in", "check_out", "min_bedrooms", "min_bathrooms", "pets", "min_price", "max_price", "sort", "amenities"},
	} {
		data := travelCatalog(t, s, "list_filters", map[string]any{"provider": source})
		for _, field := range fields {
			if !slices.Contains(data.BySource[source], field) {
				t.Errorf("%s hides supported native filter %s", source, field)
			}
		}
	}
	wunderflats := travelCatalog(t, s, "list_filters", map[string]any{"provider": "wunderflats"}).BySource["wunderflats"]
	if slices.Contains(wunderflats, "check_out") || slices.Contains(wunderflats, "sort") {
		t.Errorf("Wunderflats claims unverified native controls: %v", wunderflats)
	}
}

func TestCatalogCalendarSourceDiscovery(t *testing.T) {
	s := NewServer()
	for _, source := range []string{"google_flights", "pricewin", "go2trip", "virail"} {
		rows := travelCatalog(t, s, "providers_list", map[string]any{"category": "flights", "provider": source}).Sources
		want := source == "google_flights" || source == "pricewin"
		if len(rows) != 1 || slices.Contains(rows[0].SearchTools, "search_dates") != want {
			t.Errorf("incorrect calendar discovery for %s: %+v", source, rows)
		}
	}
}

func TestCatalogNativeBookingAndGoogleFilters(t *testing.T) {
	s := NewServer()
	for source, fields := range map[string][]string{
		"booking":       {"rooms", "children_ages", "sort"},
		"google_hotels": {"sort"},
	} {
		data := travelCatalog(t, s, "list_filters", map[string]any{"provider": source})
		for _, field := range fields {
			if !slices.Contains(data.BySource[source], field) {
				t.Errorf("%s supports %s but hides it from the agent", source, field)
			}
		}
	}
}
