package mcp

import (
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestHotelVariantCandidateAndOfferOrder(t *testing.T) {
	need := models.AccommodationNeed{Currency: "USD", CheckIn: "2027-03-01", CheckOut: "2027-03-04"}
	candidates := []models.HotelResult{
		{HotelID: "A", Name: "Top rated", Price: 90},
		{HotelID: "B", Name: "Cheapest", Price: 40, PriceConfidence: models.PriceConfidenceVerified},
	}
	got := selectAccommodationCandidateHotels(candidates, 1, need, "rating")
	if len(got) != 1 || got[0].HotelID != "A" {
		t.Fatal(got)
	}
	for _, tc := range []struct{ order, want string }{
		{"rating", "A"}, {"stars", "A"}, {"distance", "A"}, {"recommended", "A"}, {"price", "B"}, {"expensive", "A"},
	} {
		offers := []models.AccommodationOffer{
			{PropertyID: "B", PropertyName: "Cheapest", Currency: "USD", TotalPrice: 90},
			{PropertyID: "X", PropertyName: "Opaque", Currency: "USD", LeadInPrice: 1},
			{PropertyID: "F", PropertyName: "Foreign", Currency: "ARS", TotalPrice: 1},
			{PropertyID: "A", PropertyName: "Top rated", Currency: "USD", NightlyPrice: 45},
		}
		sortSearchOffers(offers, candidates, tc.order, need)
		if offers[0].PropertyID != tc.want {
			t.Fatalf("sort=%s got %+v", tc.order, offers)
		}
	}
}
