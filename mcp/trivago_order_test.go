package mcp

import "testing"

func TestTrivagoPriceOrder(t *testing.T) {
	for _, sort := range []string{"expensive", "price", "total_price", "nightly_price"} {
		req, err := buildHotelSearchRequest(map[string]any{"location": "Bangkok", "sources": []any{"trivago"}, "sort": sort, "sort_order": "desc", "check_in": "2030-03-01", "check_out": "2030-03-03"})
		if err != nil || req.Options.SortOrder != "asc" || req.Options.Sort == "expensive" {
			t.Fatalf("%s %s %v", sort, req.Options.SortOrder, err)
		}
	}
}
