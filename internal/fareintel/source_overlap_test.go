package fareintel

import (
	"slices"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestDistinctSourceCountRequiresIndependentSellersAndChannels(t *testing.T) {
	quote := func(provider, seller string) models.PriceSource {
		return models.PriceSource{Provider: provider, Seller: seller, Price: 90}
	}
	no := false
	for _, tt := range []struct {
		name, headline string
		quotes         []models.PriceSource
		want           int
	}{
		{"headline alone", "booking", nil, 1},
		{"same family", "openbnb", []models.PriceSource{quote("openbnb", ""), quote("airbnb", "")}, 1},
		{"same seller", "google_hotels", []models.PriceSource{quote("pricewin", "Booking.com"), quote("google_hotels", "booking"), quote("booking", "")}, 1},
		{"several sellers on one channel", "Agoda", []models.PriceSource{quote("google_hotels", "booking"), quote("google_hotels", "agoda")}, 1},
		{"rematching", "", []models.PriceSource{quote("google_hotels", "booking"), quote("google_hotels", "agoda"), quote("pricewin", "booking")}, 2},
		{"shared bottleneck", "google_hotels", []models.PriceSource{quote("google_hotels", "booking"), quote("google_hotels", "agoda"), quote("google_hotels", "expedia"), quote("pricewin", "booking"), quote("hotelscombined", "booking")}, 2},
		{"unavailable is not evidence", "google_hotels", []models.PriceSource{{Provider: "google_hotels", Price: 20, Provenance: models.PriceEstimated}, {Provider: "pricewin", Price: 10, MatchesRequest: &no}, {Provider: "booking"}}, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for i := 0; i < 2; i++ {
				if got := distinctSourceCount(tt.quotes, tt.headline); got != tt.want {
					t.Errorf("got %d, want %d", got, tt.want)
				}
				slices.Reverse(tt.quotes)
			}
		})
	}
}
