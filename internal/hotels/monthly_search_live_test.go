package hotels

import (
	"context"
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/testutil"
)

// Opt-in public-contract probes. They make one bounded search in each market,
// not a crawl, and exercise the source request instead of only saved fixtures.
func TestMonthlyNativeSearchLive(t *testing.T) {
	testutil.RequireLiveIntegration(t)
	now := time.Now().UTC()
	ci := time.Date(now.Year(), now.Month()+3, 1, 0, 0, 0, 0, time.UTC)
	co := addCalendarMonths(ci, 1)
	for _, tc := range []struct {
		name, city string
		enabled    *bool
		search     func(context.Context, string, HotelSearchOptions) ([]models.HotelResult, error)
	}{
		{"housinganywhere", "Berlin, Germany", &housinganywhereEnabled, SearchHousingAnywhere},
		{"uniplaces", "Lisbon", &uniplacesEnabled, SearchUniplaces},
		{"blueground", "Athens", &bluegroundEnabled, SearchBlueground},
		{"wunderflats", "Berlin", &wunderflatsEnabled, SearchWunderflats},
		{"landing", "Austin, TX", &landingEnabled, SearchLanding},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old := *tc.enabled
			*tc.enabled = true
			t.Cleanup(func() { *tc.enabled = old })
			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
			defer cancel()
			opts := HotelSearchOptions{CheckIn: ci.Format(time.DateOnly), CheckOut: co.Format(time.DateOnly),
				Guests: 2, MinBedrooms: 1, Sort: "total_price", MaxPages: 1, StayTerm: StayAuto, pageCoverage: &hotelPageCoverage{}}
			if tc.name != "wunderflats" {
				opts.RoomType, opts.Amenities = "entire_home", []string{"washer"}
			}
			rows, err := tc.search(ctx, tc.city, opts)
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) == 0 {
				t.Fatal("no inventory for the bounded live sample")
			}
			for _, row := range rows {
				if row.Price <= 0 || row.Currency == "" || len(row.Sources) != 1 {
					t.Fatalf("missing source price: %+v", row)
				}
			}
			t.Logf("%s dates=%s..%s count=%d first=%s amount=%.2f currency=%s basis=%s coverage=%s",
				tc.name, opts.CheckIn, opts.CheckOut, len(rows), rows[0].HotelID, rows[0].Price, rows[0].Currency, rows[0].PriceBasis, opts.pageCoverage.reason)
		})
	}
}
