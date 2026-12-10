package hotels

import (
	"slices"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestOpenBNBUnknownReviewsSortLast(t *testing.T) {
	zero := 0
	for _, direction := range []string{"asc", "desc"} {
		rows := []models.HotelResult{
			{Name: "missing", HeadlineProvider: "openbnb"},
			{Name: "zero", HeadlineProvider: "openbnb", SourceDetails: []models.HotelSourceDetails{{Source: "openbnb", ReviewCount: &zero}}},
			{Name: "reviewed", ReviewCount: 3},
		}
		sortHotelSearch(rows, HotelSearchOptions{Sort: "review_count", SortOrder: direction})
		if rows[2].Name != "missing" || (direction == "asc") != (rows[0].Name == "zero") {
			t.Fatalf("sort %s returned %q, %q, %q", direction, rows[0].Name, rows[1].Name, rows[2].Name)
		}
	}
}

func TestOpenBNBCrossProviderRanking(t *testing.T) {
	opts := HotelSearchOptions{CheckIn: "2027-02-01", CheckOut: "2027-02-23", Currency: "USD", StayTerm: StayAuto}
	flat := monthlyRow("wunderflats", 660)
	flat.Name, flat.Currency = "Flat", "USD"
	n := 22
	rows := []models.HotelResult{
		flat,
		{Name: "A", Rating: 4.8, RatingScale: 5, ReviewCount: 5, Currency: "USD", Price: 770, TotalPrice: 770, NightlyPrice: 20, PriceBasis: models.PriceBasisRoomTotal, Sources: []models.PriceSource{{CoveredRequestedNights: &n}}},
		{Name: "B", Rating: 8, ReviewCount: 11, Currency: "USD", Price: 638, TotalPrice: 638, NightlyPrice: 29, PriceBasis: models.PriceBasisRoomTotal},
		{Name: "Unknown"},
	}
	annotateMonthlyRows(rows, opts)
	for _, tc := range []struct{ key, dir, want string }{{"nightly_price", "", "B"}, {"total_price", "desc", "A"}, {"rating", "asc", "B"}, {"review_count", "", "B"}, {"review_count", "asc", "A"}, {"nights_covered", "", "A"}} {
		opts.Sort, opts.SortOrder = tc.key, tc.dir
		got := slices.Clone(rows)
		sortHotelSearch(got, opts)
		if got[0].Name != tc.want || got[len(got)-1].Name != "Unknown" {
			t.Errorf("order %s %s first %q last %q", tc.key, tc.dir, got[0].Name, got[len(got)-1].Name)
		}
		if tc.key == "nightly_price" && got[1].Name != "Flat" {
			t.Error("monthly comparison ignored")
		}
	}
	opts.MinReviewCount = 10
	if got := filterHotels(rows, opts); len(got) != 1 || got[0].Name != "B" {
		t.Fatalf("review filter failed: %d", len(got))
	}
}
