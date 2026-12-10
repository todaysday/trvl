package travelmcp

import (
	"context"
	"net/url"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestHotelAmenityFilterRequests(t *testing.T) {
	amenities := []string{"free Wi-Fi", "wifi", "A/C", "washing machine", "work desk", "fitness centre", "family rooms", "pets allowed", "swimming pool", "pool", "unsupported"}
	for _, tt := range []struct {
		name, provider, tool, result string
		rating                       float64
		want                         []any
		ratingKey                    string
		ratingValue                  float64
	}{
		{"airbnb", "openbnb", "airbnb_search", "searchResults", 8.5, []any{"wifi", "air_conditioning", "washer", "dedicated_workspace", "gym", "pool"}, "minRating", 4.25},
		{"google", "ghotels", "search_hotels", "results", 8.5, []any{"WIFI", "AIR_CONDITIONED", "GYM", "PET_FRIENDLY", "POOL"}, "min_guest_rating", 4},
		{"googleLow", "ghotels", "search_hotels", "results", 7, []any{"WIFI", "AIR_CONDITIONED", "GYM", "PET_FRIENDLY", "POOL"}, "min_guest_rating", 3.5},
		{"googleHigh", "ghotels", "search_hotels", "results", 10, []any{"WIFI", "AIR_CONDITIONED", "GYM", "PET_FRIENDLY", "POOL"}, "min_guest_rating", 4.5},
		{"pricewin", "pricewin", "search_hotels_live", "hotels", 8.5, []any{"gym", "family", "pool"}, "", 0},
		{"airbnbUnsupported", "openbnb", "airbnb_search", "searchResults", 0, nil, "", 0},
		{"googleUnsupported", "ghotels", "search_hotels", "results", 6.9, nil, "", 0},
		{"pricewinUnsupported", "pricewin", "search_hotels_live", "hotels", 0, nil, "", 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req := hotelRequest()
			req.MinRating, req.Amenities = tt.rating, amenities
			if tt.want == nil {
				req.Amenities = []string{"laundry_service", "unknown"}
			}
			var calls atomic.Int32
			fixtureSource(t, tt.provider, map[string]func(map[string]any) any{
				tt.tool: func(args map[string]any) any {
					calls.Add(1)
					if got, sent := args["amenities"]; sent != (tt.want != nil) || sent && !reflect.DeepEqual(got, tt.want) {
						t.Errorf("amenities sent=%v got=%v, want %v", sent, got, tt.want)
					}
					for _, key := range []string{"minRating", "min_guest_rating", "min_rating"} {
						if got, sent := args[key]; sent != (key == tt.ratingKey) || sent && got != tt.ratingValue {
							t.Errorf("unexpected rating for %s, sent=%v got=%v, want %s=%v", key, sent, got, tt.ratingKey, tt.ratingValue)
						}
					}
					return map[string]any{tt.result: []any{}, "status": "completed"}
				},
			})
			_, status := SearchHotels(context.Background(), tt.provider, req)
			if status.Status != models.StatusOK || calls.Load() != 1 {
				t.Fatalf("calls=%d status=%#v", calls.Load(), status)
			}
		})
	}
}

// HotelsCombined sends URL filters directly to its renderer, outside the MCP bridge.
func TestHotelsCombinedAmenityFilterRequest(t *testing.T) {
	req := hotelRequest()
	req.MinRating, req.RefundableRequired = 8.5, true
	req.Amenities = []string{"free cancellation", "breakfast included", "free parking", "free parking", "parking", "free Wi-Fi", "wifi", "A/C", "pets allowed", "fitness center", "kitchen", "kitchenette", "unknown"}
	for _, want := range []string{
		"extendedrating=great;freebies=freecancellation,freebreakfast,freeparking;amenities=parking,wifi,ac,pets,fitness,kitchenette",
		"",
	} {
		target, err := combinedSearchOptions("https://example.test/hotels?existing=value", req)
		if err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(target)
		if err != nil {
			t.Fatal(err)
		}
		q := u.Query()
		if q.Get("fs") != want || q.Has("fs") != (want != "") || q.Get("existing") != "value" {
			t.Fatalf("unexpected HotelsCombined query %q, want fs=%q", u.RawQuery, want)
		}
		req.MinRating, req.RefundableRequired, req.Amenities = 7.9, false, []string{"breakfast", "unsupported"}
	}
}

func TestCombinedNightlyBudgetUsesStayAverageWithoutChangingQuote(t *testing.T) {
	req := hotelRequest()
	req.MaxPrice = 75
	rows := combinedParseRendered([]combinedRendered{
		{Name: "Over budget", Price: "$100", PriceBasis: models.PriceBasisRoomNightly},
		{Name: "In budget", Price: "$280", PriceBasis: models.PriceBasisRoomTotal, Offers: []combinedOffer{{Seller: "Other", Price: "$180"}}},
	}, "https://www.hotelscombined.com/hotels/Test", req)
	got := combinedFilterRows(rows, req)
	if len(got) != 1 || got[0].Price != 280 || got[0].PriceBasis != models.PriceBasisRoomTotal || got[0].NightlyPrice != 70 || got[0].PriceDerived != "nightly_price" || len(got[0].Sources) != 2 {
		t.Fatalf("rows: %+v", got)
	}
	if q := got[0].Sources[1]; q.Price != 180 || q.NightlyPrice != 0 || q.TotalPrice != 0 || q.PriceDerived != "" || q.PriceScope != "" {
		t.Fatalf("another seller inherited headline units: %+v", q)
	}
}
