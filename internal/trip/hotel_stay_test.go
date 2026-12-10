package trip

import (
	"context"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestStayCostBeforeShortlisting(t *testing.T) {
	hotels := []models.HotelResult{
		{Name: "Nightly", Price: 45, PriceBasis: models.PriceBasisRoomNightly, Currency: "USD"},
		{Name: "Stay", Price: 90, PriceBasis: models.PriceBasisTaxInclusiveTotal, Currency: "USD"},
		{Name: "Fees", Price: 25, NightlyPrice: 25, TotalPrice: 140, PriceBasis: models.PriceBasisRoomNightly, Currency: "USD"},
		{Name: "Estimate", Price: 5, NightlyPrice: 5, TotalPrice: 15, PriceBasis: models.PriceBasisLeadIn, Currency: "USD"},
	}
	picks := extractTopHotels(hotels, 3, 2)
	if len(picks) != 2 || picks[0].Name != "Stay" || picks[0].PerNight != 30 || picks[0].Total != 90 || picks[1].Name != "Nightly" || picks[1].Total != 135 {
		t.Fatalf("shortlist = %+v", picks)
	}
	result := &TripCostResult{Nights: 3}
	assembleTripCost(context.Background(), result, "USD", nil, nil, nil, nil, &models.HotelSearchResult{Success: true, Hotels: hotels}, nil, 3, 2)
	if result.Hotels.Name != "Stay" || result.Hotels.PerNight != 30 || result.Hotels.Total != 90 || result.Total != 90 || result.PerPerson != 45 {
		t.Fatalf("incorrect party cost: %+v", result)
	}
	if hotels[1].Price != 90 || hotels[1].NightlyPrice != 0 {
		t.Fatal("altered original quote")
	}
}
