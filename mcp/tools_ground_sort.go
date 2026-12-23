package mcp

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
)

// Sorting is applied before per-direction caps or the reply byte budget.
func sortGroundDisplay(rows []models.GroundRoute, order, currency string) {
	if currency == "" {
		currency = "EUR"
	}
	// A successful conversion always lands in the requested currency.
	// Keep unconverted amounts grouped, never numerically mixed with it.
	priceKey := func(r models.GroundRoute) (int, string, float64) {
		if r.ComparablePrice > 0 {
			return 0, "", r.ComparablePrice
		}
		if r.Price <= 0 || r.Currency == "" {
			return 2, "", 0
		}
		if strings.EqualFold(r.Currency, currency) {
			return 0, "", r.Price
		}
		return 1, strings.ToUpper(r.Currency), r.Price
	}
	identity := func(r models.GroundRoute) string {
		for _, ref := range r.SourceRefs {
			if ref.ID != "" {
				return ref.ID
			}
		}
		return r.BookingURL
	}
	seq := map[string]int{}
	// Parse each distinct timestamp once. A row keeps the same key even
	// when the other provider omits its offset.
	times := make(map[string]string)
	for _, r := range rows {
		if order == "departure" || order == "arrival" {
			raw := r.Departure.Time
			if order == "arrival" {
				raw = r.Arrival.Time
			}
			if _, ok := times[raw]; !ok {
				times[raw] = groundLocalTime(raw)
			}
		}
		if _, ok := seq[r.Direction]; !ok {
			seq[r.Direction] = len(seq)
		}
	}
	slices.SortStableFunc(rows, func(a, b models.GroundRoute) int {
		if a.Direction != b.Direction {
			return cmp.Compare(seq[a.Direction], seq[b.Direction])
		}
		switch order {
		case "price", "cheapest":
			x, c, p := priceKey(a)
			y, d, q := priceKey(b)
			return cmp.Or(cmp.Compare(x, y), cmp.Compare(c, d), cmp.Compare(p, q), cmp.Compare(identity(a), identity(b)), cmp.Compare(a.Provider, b.Provider))
		case "duration", "fastest":
			if a.Duration <= 0 || b.Duration <= 0 {
				return cmp.Compare(max(0, b.Duration), max(0, a.Duration))
			}
			return cmp.Compare(a.Duration, b.Duration)
		case "departure":
			return cmp.Compare(times[a.Departure.Time], times[b.Departure.Time])
		case "arrival":
			return cmp.Compare(times[a.Arrival.Time], times[b.Arrival.Time])
		}
		return 0
	})
}

// Compare known instants first. Unknown zones form a separate wall-clock
// group, followed by missing times. This preserves a transitive order.
func groundLocalTime(raw string) string {
	t, zoned, ok := parseGroundTime(raw)
	if !ok {
		return "~"
	}
	const format = "2006-01-02T15:04:05.000000000"
	if !zoned {
		return "1" + t.Format(format)
	}
	return "0" + t.UTC().Format(format)
}

func parseGroundTime(raw string) (time.Time, bool, bool) {
	raw = strings.TrimSpace(raw)
	if len(raw) < 16 {
		return time.Time{}, false, false
	}
	if raw[10] == ' ' {
		raw = raw[:10] + "T" + raw[11:]
	}
	for i, layout := range []string{
		time.RFC3339, "2006-01-02T15:04:05-0700",
		"2006-01-02T15:04Z07:00", "2006-01-02T15:04-0700",
		"2006-01-02T15:04:05", "2006-01-02T15:04",
	} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t, i < 4, true
		}
	}
	return time.Time{}, false, false
}
