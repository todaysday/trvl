package hotels

import (
	"context"
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/testutil"
)

func TestSpotahomeNativeSearchLive(t *testing.T) {
	testutil.RequireLiveIntegration(t)
	old := spotahomeEnabled
	spotahomeEnabled = true
	t.Cleanup(func() { spotahomeEnabled = old })
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	coverage := &hotelPageCoverage{}
	rows, err := SearchSpotahome(ctx, "Lisbon", HotelSearchOptions{CheckIn: "2027-03-01", CheckOut: "2027-03-23", StayTerm: StayAuto,
		Guests: 2, Sort: "total_price", MaxPages: 1, MinBedrooms: 1, pageCoverage: coverage})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) == 0 {
		t.Skip("source has no matching dated inventory for the bounded sample")
	}
	for i, row := range rows {
		if row.Currency != "EUR" || row.Price <= 0 || i > 0 && row.Price < rows[i-1].Price {
			t.Fatalf("incorrect source price unit, currency or order: %+v", row)
		}
	}
	t.Logf("count=%d first=%s monthly_rent=%.2f currency=%s coverage=%s", len(rows), rows[0].HotelID, rows[0].Price, rows[0].Currency, coverage.reason)
}
