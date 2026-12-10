package mcp

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/flights"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

func TestLegacyFlightProviderOnlyUsesSelectedSource(t *testing.T) {
	for _, test := range []struct{ provider, want string }{
		{"google", "google_flights"}, {" google_flights ", "google_flights"}, {"Kiwi", "kiwi"}, {"trvl.pricewin", "pricewin"}, {"go2trip", "go2trip"}, {"wizz_air", "wizzair"},
	} {
		called := false
		opts := flights.SearchOptions{Sources: []string{"all"}, SearchOverride: func(ctx context.Context, _, _, _ string, child flights.SearchOptions) (*models.FlightSearchResult, error) {
			called = true
			if !slices.Equal(child.Sources, []string{test.want}) || !slices.Equal(child.Sources, sources.From(ctx)) {
				t.Fatalf("%q: got %+v and %+v", test.provider, child.Sources, sources.From(ctx))
			}
			return &models.FlightSearchResult{Success: true}, nil
		}}
		_, err := dispatchFlightSearch(context.Background(), map[string]any{"provider": test.provider}, "MNL", "CEB", "2027-02-09", opts)
		if err != nil || !called {
			t.Fatalf("%q: called %t, err %v", test.provider, called, err)
		}
	}
}

func TestFlightProviderConflictPrecedesOriginLookup(t *testing.T) {
	for _, provider := range []string{"af-klm", "skiplagged", "kiwi", "google"} {
		_, _, err := handleSearchFlights(context.Background(), map[string]any{"provider": provider, "sources": []any{"go2trip"}}, nil, nil, nil)
		if err == nil || !strings.Contains(err.Error(), "conflicts") {
			t.Fatalf("%q skipped scope validation: %v", provider, err)
		}
	}
}

func TestFlightCatalogNativeFields(t *testing.T) {
	for _, tc := range []struct {
		source, supported, local string
	}{
		{"afklm", "currency", "airline"},
		{"ryanair", "currency", "adults"},
		{"kiwi", "currency", "checked_bags"},
		{"go2trip", "return_date", "currency"},
		{"pricewin", "cabin_class", "return_date"},
		{"norwegian", "currency", "return_date"},
	} {
		filters := searchFilters(sources.Flights, tc.source)
		if !slices.Contains(filters, tc.supported) || slices.Contains(filters, tc.local) {
			t.Errorf("%s native fields: %v", tc.source, filters)
		}
	}
}
