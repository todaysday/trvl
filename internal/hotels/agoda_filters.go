package hotels

import (
	"context"
	"sort"
	"strconv"
	"strings"

	"github.com/MikkoParkkola/trvl/internal/sources"
)

// agodaSearchFilterRequest follows the public frontend's
// createRequestOfIdsFilter: idsFilters.push({filterKey, ids}). Namespaces
// and IDs are advertised by citySearch aggregation.matrixGroupResults;
// property facilities and room amenities deliberately remain distinct.
func agodaSearchFilterRequest(opts HotelSearchOptions) map[string]any {
	groups := map[string][]int{}
	for _, code := range agodaFilterCodes(opts) {
		group, raw, ok := strings.Cut(code, ":")
		id, err := strconv.Atoi(raw)
		if ok && err == nil && id > 0 {
			groups[group] = append(groups[group], id)
		}
	}
	keys := make([]string, 0, len(groups))
	for key := range groups {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	ids := make([]any, 0, len(keys))
	for _, key := range keys {
		sort.Ints(groups[key])
		ids = append(ids, map[string]any{"filterKey": key, "ids": groups[key]})
	}
	ranges := []any{}
	currency := strings.ToUpper(strings.TrimSpace(opts.Currency))
	if currency == "" {
		currency = "USD"
	}
	if low, high, ok := nativeBudget(context.Background(), opts, currency, 1); ok {
		from := float64(low)
		if low > 0 {
			from -= 0.5
		}
		ranges = append(ranges, map[string]any{"filterKey": "Price", "ranges": []any{map[string]any{"from": from, "to": float64(high) + 0.49}}})
	}
	return map[string]any{"idsFilters": ids, "rangeFilters": ranges, "textFilters": []any{}}
}

func agodaFilterCodes(opts HotelSearchOptions) []string {
	requested := append([]string(nil), opts.Amenities...)
	if opts.FreeCancellation || opts.RefundableRequired {
		requested = append(requested, "free_cancellation")
	}
	if opts.MealPlan {
		requested = append(requested, "free_breakfast")
	}
	return sources.AmenityValues("agoda", requested)
}
