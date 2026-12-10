package mcp

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
)

// Explicit sorting is applied to all resolved routes, before per-direction
// caps or the reply byte budget. Equal keys retain the default ranking.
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
	seq := map[string]int{}
	for _, r := range rows {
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
			return cmp.Or(cmp.Compare(x, y), cmp.Compare(c, d), cmp.Compare(p, q))
		case "duration", "fastest":
			if a.Duration <= 0 || b.Duration <= 0 {
				return cmp.Compare(max(0, b.Duration), max(0, a.Duration))
			}
			return cmp.Compare(a.Duration, b.Duration)
		case "departure":
			return cmp.Compare(groundLocalTime(a.Departure.Time), groundLocalTime(b.Departure.Time))
		case "arrival":
			return cmp.Compare(groundLocalTime(a.Arrival.Time), groundLocalTime(b.Arrival.Time))
		}
		return 0
	})
}

func groundLocalTime(raw string) string {
	raw = strings.TrimSpace(raw)
	if len(raw) >= 16 {
		// The clock at the endpoint is local, independent of offset notation.
		clock := strings.Replace(raw[:16], " ", "T", 1)
		if _, err := time.Parse("2006-01-02T15:04", clock); err == nil {
			return clock
		}
	}
	return "~"
}
