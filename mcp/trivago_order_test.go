package mcp

import "testing"

func TestTrivagoPriceOrder(t *testing.T) {
	for _, tc := range []struct {
		sources []string
		want    string
	}{
		{[]string{"trivago"}, "asc"}, {[]string{"agoda", "trivago"}, "asc"}, {[]string{"agoda"}, "desc"},
	} {
		for _, sort := range []string{"expensive", "price", "total_price", "nightly_price"} {
			req, err := buildHotelSearchRequest(map[string]any{"location": "Bangkok", "sources": tc.sources, "sort": sort, "sort_order": "desc", "check_in": "2030-03-01", "check_out": "2030-03-03"})
			if err != nil || req.Options.SortOrder != tc.want || (tc.want == "asc" && req.Options.Sort == "expensive") {
				t.Fatalf("%v %s %s %v", tc.sources, sort, req.Options.SortOrder, err)
			}
		}
	}
}
