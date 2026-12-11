package hotels

import (
	"slices"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestRentalsOrderUnconvertedPricesWithinCurrency(t *testing.T) {
	for _, key := range []string{"price", "nightly_price", "total_price"} {
		for _, direction := range []string{"asc", "desc"} {
			opts := HotelSearchOptions{CheckIn: "2027-03-01", CheckOut: "2027-03-23", Currency: "USD", StayTerm: StayAuto, Sort: key, SortOrder: direction}
			if key == "price" && direction == "desc" {
				opts.Sort = "expensive"
			}
			var rows []models.HotelResult
			for _, r := range []struct {
				currency string
				price    float64
			}{{"EUR", 950}, {"GBP", 100}, {"USD", 1600}, {"EUR", 550}, {"EUR", 596}} {
				rows = append(rows, models.HotelResult{Price: r.price, Currency: r.currency, PriceBasis: models.PriceBasisMonthly})
			}
			ensureComparableInTargetCurrency(rows, "USD")
			annotateMonthlyRows(rows, opts)
			sortHotelSearch(rows, opts)
			got := []float64{}
			for _, r := range rows {
				got = append(got, r.Price)
			}
			want := []float64{1600, 550, 596, 950, 100}
			if direction == "desc" {
				want = []float64{1600, 950, 596, 550, 100}
			}
			if !slices.Equal(got, want) {
				t.Errorf("sort %s %s: got %v, want %v", key, direction, got, want)
			}
		}
	}
}
