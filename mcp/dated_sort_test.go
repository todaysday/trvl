package mcp

import (
	"context"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestDatedStayDefaultOrder(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	s := NewServer()
	for _, name := range []string{"search_hotels", "search_accommodations", "search_hotels_with_details"} {
		if got := s.toolDefs[name].InputSchema.Properties["sort"].Default; got != "total_price" {
			t.Errorf("%s default sort = %v", name, got)
		}
	}
	for _, tc := range []struct {
		input, want string
		defaulted   bool
	}{
		{"", "total_price", true}, {"total_price", "total_price", false},
		{"rating", "rating", false}, {"nightly_price", "nightly_price", false},
		{"price", "price", false}, {"recommended", "recommended", false},
	} {
		args := openBNBSearchArgs(nil)
		if tc.input != "" {
			args["sort"] = tc.input
		}
		req, err := buildHotelSearchRequest(args)
		if err != nil || req.Options.Sort != tc.want || req.Options.DefaultSort != tc.defaulted {
			t.Errorf("sort=%q became %q, defaulted=%v, err=%v", tc.input, req.Options.Sort, req.Options.DefaultSort, err)
		}
	}
}

func TestDatedStayDefaultBeforeChecksAndOffersLimit(t *testing.T) {
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	// The discovery order is already by stay total. A higher confidence
	// or lower base nightly rate on the second row must not change the cap.
	rows := []models.HotelResult{
		{Name: "Lower total", HotelID: "ChIJfirst", Price: 60, NightlyPrice: 60, TotalPrice: 120, Currency: "USD"},
		{Name: "Lower base", HotelID: "ChIJsecond", Price: 50, NightlyPrice: 50, TotalPrice: 160, Currency: "USD", PriceConfidence: models.PriceConfidenceVerified},
	}
	stubAccommodationRooms(t, rows)
	search := searchHotelsFunc
	searchHotelsFunc = func(ctx context.Context, location string, opts hotels.HotelSearchOptions) (*models.HotelSearchResult, error) {
		if opts.Sort != "total_price" || !opts.DefaultSort {
			t.Errorf("discovery order %q, defaulted=%v", opts.Sort, opts.DefaultSort)
		}
		return search(ctx, location, opts)
	}
	getRoomAvailabilityWithOptsFunc = func(_ context.Context, opts hotels.RoomSearchOptions) (*hotels.RoomAvailability, error) {
		room := budgetRooms(1, 0)[0]
		room.Currency = "USD"
		// After checking charges the initial estimate is no longer cheapest.
		room.Price, room.NightlyPrice, room.TotalPrice = 60, 60, 200
		room.TaxesFeesIncluded = mcpBoolPtr(true)
		if opts.HotelID == "ChIJsecond" {
			room.Price, room.NightlyPrice, room.TotalPrice = 80, 80, 160
			room.TaxesFeesIncluded = nil
		}
		return &hotels.RoomAvailability{Success: true, HotelID: opts.HotelID, Rooms: []hotels.RoomType{room}}, nil
	}
	for _, tc := range []struct {
		limit int
		want  string
		total float64
	}{{1, "Lower total", 200}, {2, "Lower base", 160}} {
		args := map[string]any{"min_price": 0, "max_price": 10000, "location": "Vienna", "check_in": futureDateAfter(10), "check_out": futureDateAfter(12), "currency": "USD", "adults": 2, "compact": false, "max_candidates": tc.limit, "max_offers": 1}
		got := callGroundTool(t, "search_accommodations", args)
		body := replyBody(t, got)
		offers, _ := body["offers"].([]any)
		if got.isError || body["compact"] != false || len(offers) != 1 {
			t.Fatalf("max_candidates=%d: %s, offers=%d", tc.limit, got.errText, len(offers))
		}
		o := offers[0].(map[string]any)
		if o["property_name"] != tc.want || o["total_price"] != tc.total || o["detail_id"] == nil {
			t.Fatalf("max_candidates=%d: got %s at %v", tc.limit, o["property_name"], o["total_price"])
		}
	}
}
