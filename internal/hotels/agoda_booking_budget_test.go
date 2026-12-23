package hotels

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
)

func TestNativeAgodaBudgetAndCacheScope(t *testing.T) {
	opts := HotelSearchOptions{Currency: "USD", MinPrice: 50.2, MaxPrice: 100.2, Amenities: []string{"free_cancellation"}, MaxPages: 2}
	for _, page := range []int{1, 2} {
		body, err := buildAgodaSearchBody(1, page, opts)
		if err != nil {
			t.Fatal(err)
		}
		var v map[string]any
		if err := json.Unmarshal(body, &v); err != nil {
			t.Fatal(err)
		}
		sr := v["variables"].(map[string]any)["CitySearchRequest"].(map[string]any)["searchRequest"].(map[string]any)
		filter := sr["filterRequest"].(map[string]any)
		ranges := filter["rangeFilters"].([]any)
		price := ranges[0].(map[string]any)
		bounds := price["ranges"].([]any)[0].(map[string]any)
		if price["filterKey"] != "Price" || bounds["from"] != 49.5 || bounds["to"] != 101.49 || len(filter["idsFilters"].([]any)) == 0 {
			t.Fatalf("page %d: %v", page, filter)
		}
	}
}

func TestBookingBudgetPreservesFiltersAndOffset(t *testing.T) {
	opts := HotelSearchOptions{Currency: "EUR", MinPrice: 80.2, MaxPrice: 120.2, Amenities: []string{"wifi"}}
	u, err := url.Parse(buildBookingSearchURL("Berlin", "2027-02-08", "2027-02-15", "EUR", 2, 25, opts))
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if !strings.Contains(q.Get("nflt"), "price=EUR-80-121-1") || !strings.Contains(q.Get("nflt"), ";") || q.Get("offset") != "25" {
		t.Fatalf("query: %v", q)
	}
}
