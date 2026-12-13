package hotels

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestHotelPriceBoundsRequireUsableRate(t *testing.T) {
	rows := []models.HotelResult{
		{Name: "No quote", PriceProvenance: models.PriceUnavailable},
		{Name: "Unknown unit", Price: 90, Currency: "USD", PriceWarnings: []string{models.PriceWarningUnknownHotelUnit}},
		{Name: "Nightly", Price: 50, Currency: "USD"},
		{Name: "Whole stay", Price: 240, NightlyPrice: 40, Currency: "USD"},
	}
	for _, tc := range []struct {
		min, max      float64
		kept, missing int
	}{
		{0, 0, 4, 0}, {1, 0, 2, 2}, {0, 50, 2, 2}, {50, 50, 1, 2}, {0, 39, 0, 2},
	} {
		got, far, omitted := filterHotelRows(slices.Clone(rows), HotelSearchOptions{MinPrice: tc.min, MaxPrice: tc.max, Currency: "USD"})
		if len(got) != tc.kept || omitted != tc.missing || far != 0 {
			t.Errorf("bounds %.2f..%.2f kept %d, missing %d, far %d", tc.min, tc.max, len(got), omitted, far)
		}
	}
	for _, sort := range []string{"rating", "review_count", "price", "recommended", "nightly_price"} {
		h := slices.Clone(rows)
		h[0].ReviewCount, h[0].Rating = 900, 10
		sortHotelSearch(h, HotelSearchOptions{Sort: sort, SortOrder: "desc", Currency: "USD"})
		if h[0].PriceForRanking() <= 0 || h[1].PriceForRanking() <= 0 {
			t.Errorf("%s put a missing quote before a priced hotel", sort)
		}
	}
}

func TestHotelMissingCurrencyIsNotTargetCurrency(t *testing.T) {
	ctx := t.Context()
	for _, pair := range [][2]string{{"", "USD"}, {"EUR", " "}} {
		if _, ok := hotelCurrencyConverter()(ctx, 33, pair[0], pair[1]); ok {
			t.Errorf("converted %q", pair)
		}
	}
	rows := []models.HotelResult{{Price: 33, ComparablePrice: 33, Sources: []models.PriceSource{{Provider: "google_hotels", Price: 33}}}}
	normalizeHotelCurrencies(ctx, rows, "USD", func(context.Context, float64, string, string) (float64, bool) {
		t.Fatal("cannot convert an unidentified currency")
		return 0, false
	})
	if rows[0].ComparablePrice != 0 || rows[0].Currency != "" {
		t.Fatalf("invented USD quote: %+v", rows[0])
	}
	models.FinalizeHotelPriceTrust(rows, "USD", time.Now(), nil)
	h := rows[0]
	if h.Price != 0 || h.PriceProvenance != models.PriceUnavailable || !slices.Contains(h.PriceWarnings, models.PriceWarningMissingCurrency) || h.Sources[0].Price != 33 {
		t.Fatalf("missing currency was not diagnosed: %+v", h)
	}
}

func TestHotelMissingPriceCountAfterMerge(t *testing.T) {
	opts := discoveryOptions()
	opts.MaxPages = 1
	opts.MinPrice = 50
	stubGooglePages(t, func(offset int, order string) (parseResult, error) {
		return parseResult{Hotels: []models.HotelResult{
			{Name: "No quote"},
			{Name: "Below minimum", Price: 30, Currency: "USD", PriceBasis: models.PriceBasisRoomNightly},
			{Name: "Meets minimum", Price: 50, Currency: "USD", PriceBasis: models.PriceBasisRoomNightly},
		}}, nil
	})
	result, err := SearchHotels(t.Context(), "Corfu", opts)
	if err != nil {
		t.Fatal(err)
	}
	if result.UnpricedOmitted != 1 || result.FartherOmitted != 0 || len(result.Hotels) != 1 || result.Hotels[0].Name != "Meets minimum" {
		t.Fatalf("wrong result or exclusions after filtering: %+v", result)
	}
}
