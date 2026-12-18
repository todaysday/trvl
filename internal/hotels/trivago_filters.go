package hotels

import (
	"fmt"
	"math"
	"slices"

	"github.com/MikkoParkkola/trvl/internal/models"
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

// The MCP has no cursor. Use the initial median to adapt the lower bands to
// local prices and currency. The final band keeps the user's upper bound.
func trivagoBands(rows []models.HotelResult, opts HotelSearchOptions) []any {
	var prices []float64
	for _, h := range rows {
		if h.NightlyPrice > 0 {
			prices = append(prices, h.NightlyPrice)
		}
	}
	if len(prices) == 0 {
		return nil
	}
	slices.Sort(prices)
	mid := prices[len(prices)/2]
	if opts.MaxPrice > 0 {
		mid = min(mid, opts.MaxPrice)
	}
	n := min(opts.MaxPages, 5) - 1
	steps := max(1, n-1)
	part := opts
	var bands []any
	for i := 1; i <= steps; i++ {
		high := math.Floor(opts.MinPrice + (mid-opts.MinPrice)*float64(i)/float64(steps))
		if high <= part.MinPrice || (opts.MaxPrice > 0 && high >= opts.MaxPrice) {
			continue
		}
		part.MaxPrice = high
		bands = append(bands, trivagoSearchFilters(part)["price_range"])
		part.MinPrice = high
	}
	if n > 1 && len(bands) > 0 {
		part.MaxPrice = opts.MaxPrice
		bands = append(bands, trivagoSearchFilters(part)["price_range"])
	}
	return bands
}
