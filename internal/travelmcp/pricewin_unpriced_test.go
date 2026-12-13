package travelmcp

import (
	"slices"
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestPriceWinUnpricedSellerLinks(t *testing.T) {
	const sellerURL = "https://www.price.win/go/ABC_123-"
	rows, err := mapPriceWinHotels(map[string]any{"hotels": []any{
		map[string]any{"name": "Test Inn", "prices": map[string]any{}, "urls": map[string]any{
			"ivivu": sellerURL, "traveloka": "https://price.win/go/second",
			"a": "https://www.price.win.invalid/go/no", "b": "javascript:void(0)",
			"c": "http://www.price.win/go/no", "d": "https://user@www.price.win/go/no",
		}},
	}}, hotelRequest())
	if err != nil || len(rows) != 1 {
		t.Fatalf("parse: %+v, %v", rows, err)
	}
	models.FinalizeHotelPriceTrust(rows, "USD", time.Now(), nil)
	h := rows[0]
	if h.BookingURL != sellerURL || len(h.SourceRefs) != 2 || h.SourceRefs[0] != (models.SourceRef{
		Source: "pricewin", Namespace: "ivivu", URL: sellerURL, Kind: "seller_link",
	}) || h.SourceRefs[1].Namespace != "traveloka" {
		t.Fatalf("missing or misclassified seller links: %+v", h)
	}
	if len(h.Sources) != 0 || h.Price != 0 || h.Currency != "" || h.TotalPrice != 0 ||
		h.PriceProvenance != models.PriceUnavailable || !h.RetrievedAt.IsZero() ||
		!slices.Contains(h.PriceWarnings, models.PriceWarningNoUsableQuote) ||
		!slices.Contains(h.PriceWarnings, "pricewin_prices_missing") {
		t.Fatalf("seller link should remain unpriced: %+v", h)
	}
}

func TestPriceWinHotelAmountEvidence(t *testing.T) {
	const sellerURL = "https://www.price.win/go/ABC"
	for _, tc := range []struct {
		amount            any
		currency, warning string
	}{
		{"123.45", "USD", ""},
		{123.45, "USD", ""},
		{123.45, " ", "pricewin_currency_missing"},
		{"1,234.50", "USD", "pricewin_invalid_amount"},
		{"$123", "USD", "pricewin_invalid_amount"},
		{"1e3", "USD", "pricewin_invalid_amount"},
		{0, "USD", "pricewin_invalid_amount"},
		{nil, "USD", "pricewin_invalid_amount"},
	} {
		rows, err := mapPriceWinHotels(map[string]any{"hotels": []any{
			map[string]any{"name": "Test Inn", "prices": map[string]any{
				"ivivu": map[string]any{"price": tc.amount, "currency": tc.currency, "url": sellerURL},
			}},
		}}, hotelRequest())
		if err != nil || len(rows) != 1 {
			t.Fatalf("parse: %+v, %v", rows, err)
		}
		h := rows[0]
		if tc.warning == "" {
			if len(h.Sources) != 1 || h.Price != 123.45 || h.TotalPrice != 123.45 || h.Currency != "USD" || len(h.PriceWarnings) != 0 {
				t.Errorf("lost valid %v: %+v", tc.amount, h)
			}
		} else if len(h.Sources) != 0 || h.BookingURL != sellerURL || h.PriceProvenance != models.PriceUnavailable ||
			!slices.Equal(h.PriceWarnings, []string{models.PriceWarningNoUsableQuote, tc.warning}) {
			t.Errorf("expected %s for %v %q: %+v", tc.warning, tc.amount, tc.currency, h)
		}
	}
}
