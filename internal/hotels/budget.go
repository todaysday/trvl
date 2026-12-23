package hotels

import (
	"context"
	"math"
	"strings"

	"github.com/MikkoParkkola/trvl/internal/destinations"
)

// nativeBudget rounds outwards only after conversion to the source's price unit.
func nativeBudget(ctx context.Context, opts HotelSearchOptions, currency string, units int) (int, int, bool) {
	from := strings.ToUpper(opts.Currency)
	if from == "" || currency == "" || opts.MaxPrice <= 0 || units <= 0 {
		return 0, 0, false
	}
	rate, code := destinations.ConvertCurrency(ctx, 1, from, currency)
	if code != currency || rate <= 0 {
		return 0, 0, false
	}
	scale := rate * float64(units)
	lo, hi := math.Floor(opts.MinPrice*scale), math.Ceil(opts.MaxPrice*scale)
	if !(lo >= 0 && hi >= lo && hi <= math.MaxInt32) {
		return 0, 0, false
	}
	return int(lo), int(hi), true
}
