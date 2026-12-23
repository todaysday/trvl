package hotels

import "testing"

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
