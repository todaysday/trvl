package mcp

import (
	"testing"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestTrivagoPreservesExplicitHotelOrder(t *testing.T) {
	for _, tc := range []struct{ sort, direction, want string }{
		{"expensive", "", "expensive"}, {"price", "desc", "expensive"}, {"total_price", "desc", "total_price"}, {"rating", "asc", "rating"},
	} {
		args := map[string]any{"location": "Berlin", "check_in": "2027-03-01", "check_out": "2027-03-04", "min_price": 0, "max_price": 1000, "sources": []string{"trivago", "booking"}, "sort": tc.sort}
		if tc.direction != "" {
			args["sort_order"] = tc.direction
		}
		req, err := buildHotelSearchRequest(args)
		if err != nil || req.Options.Sort != tc.want || req.Options.SortOrder != tc.direction {
			t.Errorf("%s/%s: options=%+v err=%v", tc.sort, tc.direction, req.Options, err)
		}
	}
}

func TestStayOffersPriceDescending(t *testing.T) {
	need := models.AccommodationNeed{Currency: "USD", CheckIn: "2027-03-01", CheckOut: "2027-03-04"}
	offers := []models.AccommodationOffer{{PropertyID: "low", Currency: "USD", TotalPrice: 100}, {PropertyID: "high", Currency: "USD", TotalPrice: 300}}
	sortStayOffers(offers, nil, nil, hotels.HotelSearchOptions{Sort: "price", SortOrder: "desc"}, need)
	if offers[0].PropertyID != "high" {
		t.Fatalf("descending order lost: %+v", offers)
	}
}
