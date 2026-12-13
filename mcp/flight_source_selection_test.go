package mcp

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/flights"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
	"github.com/MikkoParkkola/trvl/internal/testutil"
)

func TestGoogleQuotaMCPAlternativeIsOptionalAndPreservesTrip(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	testutil.ConfigureMCPSource(t, "pricewin", nil)
	date := time.Now().AddDate(0, 1, 0).Format("2006-01-02")
	orig := dispatchFlightSearchFunc
	t.Cleanup(func() { dispatchFlightSearchFunc = orig })
	var calls int
	dispatchFlightSearchFunc = func(_ context.Context, _ map[string]any, _, _, _ string, opts flights.SearchOptions) (*models.FlightSearchResult, error) {
		calls++
		if !slices.Equal(opts.Sources, []string{"google_flights"}) {
			t.Errorf("provider restriction widened: %+v", opts.Sources)
		}
		return &models.FlightSearchResult{ProviderStatuses: []models.ProviderStatus{{
			ID: "google_flights", Name: "Google Flights", Status: models.StatusRateLimited,
			Error: "Google quota refusal (code 13)", FixHintCode: "GOOGLE_COOLDOWN",
		}}}, models.ErrRateLimited
	}
	server := NewServer()
	args := map[string]any{"origin": "MNL", "destination": "CEB", "departure_date": date, "provider": "google",
		"adults": 2, "max_stops": "nonstop", "sort_by": "cheapest", "depart_after": "06:00", "compact": false}
	_, resp, failed := callTool(t, server, "search_flights", args)
	choices, _ := resp["suggestions"].([]any)
	if failed || calls != 1 || resp["success"] != false || len(choices) != 1 {
		t.Fatalf("expected exactly one failed search and one suggestion, got %d calls, %+v", calls, resp)
	}
	choice := choices[0].(map[string]any)
	p := choice["params"].(map[string]any)
	ids := p["sources"].([]any)
	if choice["action"] != "search_flights" || len(ids) != 2 || ids[0] != "kiwi" || ids[1] != "pricewin" ||
		p["origin"] != "MNL" || p["destination"] != "CEB" || p["departure_date"] != date || p["adults"] != float64(2) ||
		p["compact"] != false || p["sort_by"] != "cheapest" || p["max_stops"] != "nonstop" || p["depart_after"] != "06:00" || p["provider"] != nil || p["currency"] != nil {
		t.Fatalf("invalid alternate query: %+v", choice)
	}
	args["checked_bags"] = 1
	_, resp, failed = callTool(t, server, "search_flights", args)
	if failed || calls != 2 || resp["suggestions"] != nil {
		t.Fatalf("unsupported filter silently dropped: %+v", resp)
	}
}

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
