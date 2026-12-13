package hotels

import (
	"math"
	"strings"

	"github.com/MikkoParkkola/trvl/internal/models"
)

// The list includes a preview index and ads alongside the full cards.
// Only the direct organic entry contains both identity and per-hotel rates.
func googleDirectCards(data any, currency string) []models.HotelResult {
	var hotels []models.HotelResult
	list, _ := googleRPCAt(data, 8).([]any)
	for _, row := range list {
		fields, _ := googleRPCAt(row, 1).(map[string]any)
		entry, _ := fields["179305178"].([]any)
		if len(entry) == 0 || strings.TrimSpace(googleRPCText(entry, 1)) == "" {
			continue
		}
		id, refs := googleRPCRefs(entry)
		if id == "" {
			continue
		}
		h := parseOrganicHotel(entry, "")
		h.HotelID, h.SourceRefs = id, refs
		if warning := googleDirectRate(&h, entry, currency); warning != "" {
			h.Price, h.Currency = 0, ""
			h.PriceWarnings = []string{warning}
		}
		hotels = append(hotels, h)
	}
	return hotels
}

func googleMissingRateReason(entry []any) string {
	// A null slot is common. A populated slot with a different structure
	// should surface separately so a format change can be diagnosed.
	for _, path := range [][]int{{6}, {6, 2}, {6, 2, 1}} {
		raw := googleRPCAt(entry, path...)
		if raw == nil {
			return "google_price_missing"
		}
		if _, ok := raw.([]any); !ok {
			return "google_price_unparsed"
		}
	}
	return "google_price_unparsed"
}

// The search parameters and the individual rate may each carry dates and
// currency. Reject conflicting echoes before deriving any nightly amount.
// The search-wide budget and the metadata next to a missing rate do not
// establish a price or whether the hotel is sold out.
func googleDirectRate(h *models.HotelResult, entry []any, currency string) string {
	if h.Price <= 0 {
		return googleMissingRateReason(entry)
	}
	if len(h.Currency) != 3 {
		return "google_currency_missing"
	}
	if (currency != "" && !strings.EqualFold(currency, h.Currency)) ||
		(googleRPCAt(entry, 6, 2, 15) != nil && googleRPCText(entry, 6, 2, 15) != h.Currency) {
		return "google_currency_mismatch"
	}
	in := googleRPCDate(googleRPCAt(entry, 6, 1, 4, 0))
	out := googleRPCDate(googleRPCAt(entry, 6, 1, 4, 1))
	if in == "" || out <= in {
		return "google_dates_missing"
	}
	if dates := googleRPCAt(entry, 6, 2, 8); dates != nil &&
		(googleRPCDate(googleRPCAt(dates, 0)) != in || googleRPCDate(googleRPCAt(dates, 1)) != out) {
		return "google_dates_mismatch"
	}
	// The displayed headline is rounded to whole units. For longer stays,
	// use the underlying rate only when it agrees with that headline.
	if exact := googleRPCNumber(entry, 6, 2, 1, 2); exact > 0 && math.Round(exact) == h.Price {
		h.Price = exact
	}
	setGoogleHTMLQuote(h, in, out)
	return ""
}
