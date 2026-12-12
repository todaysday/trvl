package models

import (
	"testing"
	"time"
)

func TestHotelVariantNormalizeStayPrice(t *testing.T) {
	for _, tc := range []struct {
		basis                 string
		price, nightly, total float64
	}{
		{PriceBasisRoomNightly, 45, 45, 135}, {PriceBasisRoomTotal, 90, 30, 90}, {PriceBasisTaxInclusiveTotal, 91, 91.0 / 3.0, 91},
		{PriceBasisMonthly, 1100, 0, 0}, {PriceBasisLeadIn, 2, 0, 0}, {"", 2, 0, 0},
	} {
		nightly, total := NormalizeHotelPrice(tc.price, tc.basis, "2028-02-27", "2028-03-01")
		if nightly != tc.nightly || total != tc.total {
			t.Fatalf("%+v got %g / %g", tc, nightly, total)
		}
	}
	if nightly, total := NormalizeHotelPrice(80, PriceBasisRoomNightly, "2028-03-03", "2028-03-01"); nightly != 80 || total != 0 {
		t.Fatal("invented a stay amount")
	}
}

func TestHotelVariantCompareEquivalentUnitsAndKeepRawQuotes(t *testing.T) {
	rows := []HotelResult{{Name: "Dated", Sources: []PriceSource{
		{Provider: "agoda", Price: 45, PriceBasis: PriceBasisRoomNightly, PriceScope: "per_room", Currency: "USD"},
		{Provider: "pricewin", Price: 180, PriceBasis: PriceBasisRoomTotal, PriceScope: "entire_party", Currency: "USD"},
	}}}
	for pass := 0; pass < 2; pass++ {
		PrepareHotelStayPrices(rows, "2027-03-02", "2027-03-05", 3, []int{7}, 2)
		FinalizeHotelPriceTrust(rows, "USD", time.Now(), nil)
		h := rows[0]
		if h.HeadlineProvider != "pricewin" || h.Price != 180 || h.TotalPrice != 180 || h.NightlyPrice != 60 || h.PriceForRanking() != 60 || h.PriceDerived != "nightly_price" || h.PriceScope != "entire_party" || h.Savings != 30 || h.CheapestSource != "pricewin" {
			t.Fatalf("pass %d headline %+v", pass, h)
		}
		if h.Sources[0].Price != 45 || h.Sources[0].TotalPrice != 135 || h.Sources[0].NightlyPrice != 45 || h.Sources[0].PriceDerived != "total_price" || h.Sources[0].PriceScope != "per_room" || h.Sources[0].TaxesFeesIncluded != nil {
			t.Fatalf("source mutated %+v", h.Sources[0])
		}
	}
	rows[0].Sources = rows[0].Sources[:1]
	FinalizeHotelPriceTrust(rows, "USD", time.Now(), nil)
	if h := rows[0]; h.Price != 90 || h.NightlyPrice != 90 || h.TotalPrice != 270 || h.PriceScope != "entire_party" || h.Sources[0].Price != 45 {
		t.Fatalf("per-room multiplier wrong: %+v", h)
	}
}

func TestHotelVariantUnknownUnitsAndWrongDates(t *testing.T) {
	otherRooms := 1
	rows := []HotelResult{{Name: "Verify", Sources: []PriceSource{
		{Provider: "google_hotels", Price: 1, PriceBasis: PriceBasisLeadIn, Currency: "USD", Warnings: []string{PriceWarningUnknownHotelUnit}},
		{Provider: "pricewin", Price: 30, PriceBasis: PriceBasisRoomTotal, PriceScope: "entire_party", Currency: "USD", Rooms: &otherRooms},
		{Provider: "openbnb", Price: 10, PriceBasis: PriceBasisRoomTotal, Currency: "USD", CheckIn: "2027-03-03", CheckOut: "2027-03-04"},
	}}}
	PrepareHotelStayPrices(rows, "2027-03-02", "2027-03-05", 3, []int{7}, 2)
	FinalizeHotelPriceTrust(rows, "USD", time.Now(), nil)
	h := rows[0]
	if h.HeadlineProvider != "google_hotels" || h.NightlyPrice != 0 || h.TotalPrice != 0 || h.PriceForRanking() != 0 || h.Savings != 0 || h.Sources[2].NightlyPrice != 10 {
		t.Fatalf("unknown or mismatched quote: %+v", h)
	}
}

func TestHotelVariantExplicitTotalsSurviveCurrencyNormalization(t *testing.T) {
	rows := []HotelResult{{Name: "Fees", Sources: []PriceSource{{Provider: "openbnb", Price: 330, Currency: "EUR", PriceScope: "entire_party", PriceBasis: PriceBasisRoomTotal, NightlyPrice: 100, TotalPrice: 330}}}}
	PrepareHotelStayPrices(rows, "2027-03-02", "2027-03-05", 2, nil, 1)
	FinalizeHotelPriceTrust(rows, "USD", time.Now(), func(n float64, from, to string) (float64, bool) { return n * 2, true })
	h := rows[0]
	if h.Currency != "USD" || h.Price != 660 || h.TotalPrice != 660 || h.NightlyPrice != 200 || h.PriceForRanking() != 200 || h.PriceDerived != "" || h.Sources[0].Price != 330 || h.Sources[0].Currency != "EUR" {
		t.Fatalf("nightly, fees or original currency lost %+v", h)
	}
}
