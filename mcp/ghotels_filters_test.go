package mcp

import (
	"context"
	"reflect"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestNativeGoogleAccommodationFilters(t *testing.T) {
	stubHotelSearch(t, nil)
	calls := make(chan map[string]any, 4)
	searchHotelsFunc = func(_ context.Context, _ string, o hotels.HotelSearchOptions) (*models.HotelSearchResult, error) {
		if !reflect.DeepEqual(o.Sources, []string{"google_hotels"}) {
			t.Errorf("wrong source: %+v", o.Sources)
		}
		v := map[string]any{}
		if hotels.GoogleRPCSearch(o) {
			v["brands"] = o.Brands
			v["special_offers"] = o.SpecialOffers
			v["min_guest_rating"] = o.MinRating
		}
		calls <- v
		return &models.HotelSearchResult{Success: true}, nil
	}
	props := searchAccommodationsTool().InputSchema.Properties
	if props["brands"].Type != "array" || props["special_offers"].Type != "boolean" || props["brand"].Type != "string" {
		t.Fatal("Google Hotels filters missing or shared name filter overwritten")
	}
	args := map[string]any{"location": "Chicago", "check_in": "2099-05-03", "check_out": "2099-05-06", "sources": []any{"google_hotels"},
		"brands": []any{"Hilton", "Best Western", "FOUR-SEASONS", "hilton"}, "special_offers": true, "min_rating": 8.0}
	for _, filtered := range []bool{true, false} {
		if !filtered {
			delete(args, "brands")
			delete(args, "special_offers")
			args["brand"] = "ibis"
		}
		_, _, err := handleSearchAccommodations(context.Background(), args, nil, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(calls) != 1 {
			t.Fatalf("got %d calls, want one", len(calls))
		}
		got := <-calls
		if filtered {
			if !reflect.DeepEqual(got["brands"], []string{"BEST_WESTERN", "FOUR_SEASONS", "HILTON"}) || got["special_offers"] != true || got["min_guest_rating"] != 8.0 {
				t.Fatalf("filters lost on the native route: %v", got)
			}
		} else if brands, _ := got["brands"].([]string); len(brands) > 0 || got["special_offers"] == true || got["brand"] != nil {
			t.Fatalf("local brand substring leaked into initial provider filtering: %v", got)
		}
	}
	for _, bad := range []any{[]any{"Hilton", "unknown"}, []any{42}, true} {
		args["brands"] = bad
		if _, _, err := handleSearchAccommodations(context.Background(), args, nil, nil, nil); err == nil || len(calls) != 0 {
			t.Fatalf("invalid brand list %v reached discovery", bad)
		}
	}
}

// Unsupported source-specific filters do not participate in validation or
// the shared search key. Invalid inputs for a selected source must fail
// before an unintentionally broader search is sent.
func TestGHotelsAndPriceWinFilterScope(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	args := func(ids ...string) map[string]any {
		a := map[string]any{"location": "Chicago", "check_in": "2099-05-03", "check_out": "2099-05-06", "brand": "ibis"}
		if len(ids) > 0 {
			a["sources"] = ids
		}
		return a
	}
	for _, tc := range []struct {
		source, other, key string
		value              any
	}{
		{"google_hotels", "pricewin", "brands", []any{"unknown"}},
		{"google_hotels", "pricewin", "brands", nil},
		{"google_hotels", "pricewin", "special_offers", "true"},
		{"pricewin", "google_hotels", "hotel_name", []any{"hotel"}},
		{"pricewin", "google_hotels", "area", map[string]any{}},
		{"pricewin", "google_hotels", "area", "   "},
	} {
		for _, source := range []string{tc.source, tc.other} {
			a := args(source)
			a[tc.key] = tc.value
			r, err := buildHotelSearchRequest(a)
			if source == tc.source {
				if err == nil {
					t.Fatalf("%s ignored invalid %s", source, tc.key)
				}
			} else if err != nil || r.Options.Brand != "ibis" || r.Options.Area != "" || r.Options.HotelName != "" ||
				len(r.Options.Brands) > 0 || r.Options.SpecialOffers {
				t.Fatalf("%s was affected by %s for %s: %+v, %v", source, tc.key, tc.source, r.Options, err)
			}
		}
	}
	for _, ids := range [][]string{nil, {"google_hotels", "pricewin"}, {"pricewin"}, {"google_hotels"}, {"openbnb"}} {
		a := args(ids...)
		a["brands"], a["special_offers"] = []any{"Hilton"}, true
		a["hotel_name"], a["area"] = " Name ", " Area "
		r, err := buildHotelSearchRequest(a)
		if err != nil {
			t.Fatal(err)
		}
		wantG := len(ids) != 1 || ids[0] == "google_hotels"
		wantP := len(ids) != 1 || ids[0] == "pricewin"
		o := r.Options
		if o.Brand != "ibis" || o.SpecialOffers != wantG || (len(o.Brands) > 0) != wantG ||
			(o.HotelName != "") != wantP || (o.Area != "") != wantP {
			t.Fatalf("wrong selected filters for %v: %+v", ids, o)
		}
	}
}
