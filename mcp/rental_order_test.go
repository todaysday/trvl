package mcp

import (
	"context"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/preferences"
)

func TestRentalPriceOrderSurvivesDistrictDefaults(t *testing.T) {
	original := searchHotelsFunc
	t.Cleanup(func() { searchHotelsFunc = original })
	searchHotelsFunc = func(context.Context, string, hotels.HotelSearchOptions) (*models.HotelSearchResult, error) {
		return &models.HotelSearchResult{Hotels: []models.HotelResult{
			{Name: "One", Address: "Lisbon", Price: 550, Currency: "EUR", PriceBasis: models.PriceBasisMonthly},
			{Name: "Two", Address: "Avenida do Mar", Price: 1000, Currency: "EUR", PriceBasis: models.PriceBasisMonthly},
		}}, nil
	}
	for _, tc := range []struct{ order, district, want string }{
		{"", "", "One"}, {"price", "", "One"}, {"total_price", "", "One"}, {"recommended", "", "Two"}, {"price", "Avenida", "Two"},
	} {
		prefs := &preferences.Preferences{}
		if tc.district != "" {
			prefs.PreferredDistricts = map[string][]string{"Lisbon": {tc.district}}
		}
		r, err := runHotelSearch(context.Background(), hotelSearchRequest{Location: "Lisbon", Prefs: prefs, Options: hotels.HotelSearchOptions{Sort: tc.order}})
		if err != nil {
			t.Fatal(err)
		}
		_, monthly, _ := separateMonthlyAlternatives(r.Hotels, models.AccommodationNeed{}, "USD", 1)
		if len(monthly) != 1 || monthly[0].Name != tc.want {
			t.Errorf("sort=%q district=%q expected %s, got %v", tc.order, tc.district, tc.want, monthly)
		}
	}
}
