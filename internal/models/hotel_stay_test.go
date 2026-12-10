package models

import "testing"

func TestStayPricesPreserveQuoteUnits(t *testing.T) {
	for _, tc := range []struct {
		h            HotelResult
		nights       int
		night, total float64
	}{
		{HotelResult{Price: 90, PriceBasis: PriceBasisRoomTotal}, 3, 30, 90},
		{HotelResult{Price: 90, PriceBasis: PriceBasisTaxInclusiveTotal}, 0, 0, 90},
		{HotelResult{Price: 35, PriceBasis: PriceBasisRoomNightly}, 3, 35, 105},
		{HotelResult{Price: 35, PriceBasis: PriceBasisRoomNightly, NightlyPrice: 35, TotalPrice: 117}, 3, 35, 117},
		{HotelResult{Price: 90, PriceBasis: PriceBasisLeadIn}, 3, 0, 0},
		{HotelResult{Price: 90, PriceBasis: PriceBasisMonthly}, 30, 0, 0},
		{HotelResult{Price: 35}, 3, 35, 105},
	} {
		n, tol := tc.h.StayPrices(tc.nights)
		if n != tc.night || tol != tc.total {
			t.Errorf("%s got %g / %g want %g / %g", tc.h.PriceBasis, n, tol, tc.night, tc.total)
		}
	}
}

func TestCheapestHotelStayCohort(t *testing.T) {
	rows := []HotelResult{
		{Price: 3, Currency: "EUR", PriceBasis: PriceBasisRoomNightly},
		{Price: 60, Currency: "USD", ComparablePrice: 60, PriceBasis: PriceBasisRoomNightly},
		{Price: 90, Currency: "USD", ComparablePrice: 90, PriceBasis: PriceBasisRoomTotal},
		{Price: 10000, Currency: "JPY", ComparablePrice: 70, PriceBasis: PriceBasisRoomTotal},
	}
	for currency, want := range map[string]float64{"USD": 90, "": 10000, "PHP": 0} {
		if got := CheapestHotelStay(rows, 3, currency); got.Price != want {
			t.Errorf("%q got %v want %v", currency, got.Price, want)
		}
	}
}
