package hotels

import (
	"slices"
	"testing"
)

func TestWunderflatsOccupancyBeforeRanking(t *testing.T) {
	rows := wunderflatsRows(wunderflatsListingResults{Items: []wunderflatsListing{
		{ID: "single", Accommodates: 1, Price: 100000, Currency: "EUR"},
		{ID: "double", Accommodates: 2, Price: 110000, Currency: "EUR"},
		{ID: "unknown", Price: 120000, Currency: "EUR"},
	}}, 2)
	if len(rows) != 2 || rows[0].HotelID != "double" || rows[1].HotelID != "unknown" ||
		!slices.Contains(rows[1].PriceWarnings, "occupancy_unverified") {
		t.Fatalf("wrong occupancy handling %v", rows)
	}
}
