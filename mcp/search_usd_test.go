package mcp

import (
	"context"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

func TestSearchRequestsUSD(t *testing.T) {
	s := NewServer()
	orig := searchHotelsFunc
	t.Cleanup(func() { searchHotelsFunc = orig })
	var calls int
	searchHotelsFunc = func(ctx context.Context, _ string, opts hotels.HotelSearchOptions) (*models.HotelSearchResult, error) {
		calls++
		if opts.Currency != "USD" || sources.RequestCurrency(ctx) != "USD" {
			t.Fatalf("provider asked for %q", opts.Currency)
		}
		return &models.HotelSearchResult{Success: true}, nil
	}
	for _, tool := range []string{"search_hotels", "travel"} {
		for _, currency := range []string{"", "EUR"} {
			params := map[string]any{"location": "Manila", "check_in": futureDateAfter(30), "check_out": futureDateAfter(33)}
			if currency != "" {
				params["currency"] = currency
			}
			args := params
			if tool == "travel" {
				args = map[string]any{"intent": "search_hotels", "params": params}
			}
			_, _, err := s.handlers[tool](context.Background(), args, nil, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if argString(params, "currency") != currency {
				t.Fatalf("modified client inputs: %v", params)
			}
		}
	}
	if calls != 4 {
		t.Fatalf("got %d provider calls", calls)
	}
	for _, name := range []string{"search_accommodations", "search_hotels", "hotel_rooms", "search_flights", "search_ground", "search_cars", "plan_trip"} {
		if _, ok := s.toolDefs[name].InputSchema.Properties["currency"]; ok {
			t.Errorf("%s exposes currency", name)
		}
		if got := searchRequestArgs(name, map[string]any{"currency": "EUR"})["currency"]; got != "USD" {
			t.Errorf("%s requested %v", name, got)
		}
	}
	for _, name := range []string{"mark_trip_booked", "watch_price", "add_booking", "calculate_points_value", "trip_workspace"} {
		if got := searchRequestArgs(name, map[string]any{"currency": "EUR"})["currency"]; got != "EUR" {
			t.Errorf("%s relabelled %v", name, got)
		}
	}
}
