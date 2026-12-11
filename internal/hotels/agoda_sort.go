package hotels

import "strings"

// agodaSearchSorting uses the sortMatrix advertised in the captured native
// citySearch response (testdata/agoda_search.json). Only lowest price and
// highest guest score are documented there. The public search frontend also
// advertises Price/Desc (HighestPrice). Unsupported directions keep the
// source's recommendation order and are sorted locally after retrieval.
func agodaSearchSorting(opts HotelSearchOptions) map[string]any {
	field, direction := "Ranking", "Desc"
	order := strings.ToLower(strings.TrimSpace(opts.SortOrder))
	switch strings.ToLower(strings.TrimSpace(opts.Sort)) {
	case "", "price", "cheapest", "nightly_price", "total_price":
		field, direction = "Price", "Asc"
		if order == "desc" {
			direction = "Desc"
		}
	case "expensive":
		field, direction = "Price", "Desc"
	case "rating":
		if order != "asc" {
			field, direction = "AllGuestsReviewScore", "Desc"
		}
	}
	return map[string]any{"sortField": field, "sortOrder": direction, "sortParams": nil}
}
