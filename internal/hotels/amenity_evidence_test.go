package hotels

import (
	"github.com/MikkoParkkola/trvl/internal/models"
	"reflect"
	"testing"
)

func TestAmenityFilterKeepsIncompleteListings(t *testing.T) {
	rows := make([]models.HotelResult, 50)
	for i := range rows {
		rows[i] = models.HotelResult{Name: "Apartment", Amenities: []string{"free_wifi", "washer"}}
	}
	got, _ := filterHotelsCounted(rows, HotelSearchOptions{Amenities: []string{"wifi", "washing machine", "balcony"}})
	if len(got) != 50 {
		t.Fatalf("got %d listings, want 50", len(got))
	}
	for _, hotel := range got {
		if !reflect.DeepEqual(hotel.UnverifiedAmenities, []string{"balcony"}) {
			t.Fatalf("unverified: %v", hotel.UnverifiedAmenities)
		}
	}
}
