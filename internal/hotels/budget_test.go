package hotels

import (
	"github.com/MikkoParkkola/trvl/internal/models"
	"testing"
)

func TestNativeBudget(t *testing.T) {
	for _, tc := range []struct{ units, lo, hi int }{{1, 45, 56}, {7, 316, 387}, {30, 1357, 1658}, {3000, 135750, 165750}} {
		lo, hi, ok := nativeBudget(t.Context(), HotelSearchOptions{Currency: "USD", MinPrice: 45.25, MaxPrice: 55.25}, "USD", tc.units)
		if !ok || lo != tc.lo || hi != tc.hi {
			t.Fatal(tc, lo, hi, ok)
		}
	}
	if l, h, ok := nativeBudget(t.Context(), HotelSearchOptions{Currency: "USD", MaxPrice: 50}, "USD", 30); !ok || l != 0 || h != 1500 {
		t.Fatal(l, h, ok)
	}
}

func TestStayBudgetPartition(t *testing.T) {
	opts := HotelSearchOptions{MinPrice: 50, MaxPrice: 100, CheckIn: "2027-03-01", CheckOut: "2027-03-04", Currency: "USD", SeparateUnverified: true}
	var rows []models.HotelResult
	for _, total := range []float64{149.99, 150, 300, 300.01, 0} {
		rows = append(rows, models.HotelResult{TotalPrice: total, Price: total / 3, Currency: "USD", NightlyPrice: total / 3})
	}
	rows = append(rows, models.HotelResult{Price: 70, Currency: "CHF"})
	var unknown []models.HotelResult
	got, _, omitted := partitionBudget(t.Context(), rows, opts, &unknown)
	if len(got) != 2 || got[0].TotalPrice != 150 || got[1].TotalPrice != 300 || omitted != 0 || len(unknown) != 2 || unknown[0].PriceReason != "missing_price" || unknown[1].PriceReason != "currency_mismatch" {
		t.Fatalf("%v %v %d", got, unknown, omitted)
	}
}

func TestBudgetSellerAndUndatedUnits(t *testing.T) {
	opts := HotelSearchOptions{SeparateUnverified: true, Currency: "USD", MinPrice: 50, MaxPrice: 70}
	row := models.HotelResult{Price: 40, Currency: "USD", PriceBasis: models.PriceBasisRoomNightly, Sources: models.HotelSources{
		{Provider: "first", Price: 40, Currency: "USD", PriceBasis: models.PriceBasisRoomNightly},
		{Provider: "second", Price: 60, Currency: "USD", PriceBasis: models.PriceBasisRoomNightly},
	}}
	var unknown []models.HotelResult
	got, _, _ := partitionBudget(t.Context(), []models.HotelResult{row, {Price: 60, PriceBasis: models.PriceBasisRoomTotal, Currency: "USD"}}, opts, &unknown)
	if len(got) != 1 || got[0].Price != 60 || len(got[0].Sources) != 1 || len(unknown) != 1 || unknown[0].PriceReason != "unknown_basis" {
		t.Fatalf("matches %+v unknown %+v", got, unknown)
	}
}
