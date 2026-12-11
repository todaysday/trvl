package hotels

import (
	"fmt"
	"math"

	"github.com/MikkoParkkola/trvl/internal/sources"
)

// trivagoSearchFilters uses the public /mcp tools/list schema, checked
// 2026-12-11. It advertises filter objects and integer price bands, but no
// sort argument. These filters must run upstream before its result limit.
func trivagoSearchFilters(opts HotelSearchOptions) map[string]any {
	args := map[string]any{}
	filters := map[string]bool{}
	for _, code := range sources.AmenityValues("trivago", opts.Amenities) {
		filters[code] = true
	}
	if opts.FreeCancellation || opts.RefundableRequired {
		filters["freeCancellation"] = true
	}
	if len(filters) > 0 {
		args["filters"] = filters
	}
	if opts.Stars > 0 && opts.Stars <= 5 {
		stars := map[string]bool{}
		for n := opts.Stars; n <= 5; n++ {
			stars[fmt.Sprintf("%dstar", n)] = true
		}
		args["hotel_rating"] = stars
	}
	for _, rating := range []float64{8.5, 8, 7.5, 7} {
		if opts.MinRating >= rating {
			args["review_rating"] = map[string]bool{fmt.Sprintf("rating%d", int(rating*10)): true}
			break
		}
	}
	band := map[string]any{"budgetType": "PRICE_PER_NIGHT"}
	// Round outwards so integer-only upstream filters cannot discard a
	// valid fractional-price offer. The exact bounds are enforced locally.
	if opts.MinPrice > 0 && opts.MinPrice <= math.MaxInt32 {
		band["minPrice"] = int(math.Floor(opts.MinPrice))
	}
	if opts.MaxPrice > 0 && opts.MaxPrice <= math.MaxInt32 {
		band["maxPrice"] = int(math.Ceil(opts.MaxPrice))
	}
	if low, ok := band["minPrice"].(int); ok {
		if high, ok := band["maxPrice"].(int); ok && low >= high {
			// The endpoint requires min < max. Omitting the lower bound
			// keeps an equal-price request broad enough for local filtering.
			delete(band, "minPrice")
		}
	}
	if len(band) > 1 {
		args["price_range"] = band
	}
	return args
}
