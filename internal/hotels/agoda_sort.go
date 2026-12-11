package hotels

import (
	"strings"

	"github.com/MikkoParkkola/trvl/internal/sources"
)

// agodaSearchSorting uses the sortMatrix advertised in the captured native
// citySearch response (testdata/agoda_search.json). Only lowest price and
// highest guest score are documented there. The public search frontend also
// advertises Price/Desc (HighestPrice). Unsupported directions keep the
// source's recommendation order and are sorted locally after retrieval.
func agodaSearchSorting(opts HotelSearchOptions) map[string]any {
	field, direction := "Ranking", "Desc"
	order := sources.HotelOrderingFor("agoda", opts.Sort, opts.SortOrder)
	if sourceField, sourceDirection, ok := strings.Cut(order.SourceOrder, "/"); ok {
		field, direction = sourceField, sourceDirection
	}
	return map[string]any{"sortField": field, "sortOrder": direction, "sortParams": nil}
}
