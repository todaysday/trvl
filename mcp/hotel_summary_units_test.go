package mcp

import (
	"strings"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestSummaryNightlyAndRatingScales(t *testing.T) {
	rows := []models.HotelResult{
		{Name: "Unknown", Price: 2, Currency: "USD", PriceBasis: models.PriceBasisLeadIn},
		{Name: "Stay", Price: 90, NightlyPrice: 30, TotalPrice: 90, ComparablePrice: 90, Currency: "USD", PriceBasis: models.PriceBasisRoomTotal, Rating: 8.7, RatingScale: 10},
		{Name: "Night", Price: 45, Currency: "USD", ComparablePrice: 45, PriceBasis: models.PriceBasisRoomNightly, Rating: 4.8, RatingScale: 5},
	}
	got := hotelSummaryText(&models.HotelSearchResult{Success: true, Count: len(rows), Hotels: rows}, "Manila")
	for _, want := range []string{"USD30/night (Stay)", "USD90.00", "Night (9.6/10)"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
	if strings.Contains(hotelSummaryText(&models.HotelSearchResult{Success: true, Count: 1, Hotels: rows[:1]}, "Manila"), "/night") {
		t.Fatal("assigned a unit to a bare lead-in")
	}
}
