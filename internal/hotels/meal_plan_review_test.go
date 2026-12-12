package hotels

import (
	"slices"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/sources"
)

func TestBridgeHotelRequestBreakfastScope(t *testing.T) {
	for _, included := range []bool{false, true} {
		opts := HotelSearchOptions{Amenities: []string{"breakfast"}, MealPlan: included}
		req := bridgeHotelRequest("Manila", opts)
		if !slices.Equal(sources.AmenityValues("google_hotels", req.Amenities), []string{"BREAKFAST"}) {
			t.Fatalf("lost or duplicated generic breakfast filter, meal_plan=%v", included)
		}
		free := slices.ContainsFunc(req.Amenities, func(name string) bool {
			return sources.HotelsCombinedFreebie(name) == "freebreakfast"
		})
		if free != included {
			t.Errorf("HotelsCombined free breakfast=%v, meal_plan=%v", free, included)
		}
	}
}
