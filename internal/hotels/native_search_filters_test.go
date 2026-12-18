package hotels

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"testing"
)

func TestTrivagoNativeFiltersReachOnlySearchCall(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req trivagoRPCRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "filters")
			fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
		case "tools/list":
			w.Write(readTrivagoFixture(t, "trivago_tools_list.json"))
		case "tools/call":
			calls++
			args := req.Params.(map[string]any)["arguments"].(map[string]any)
			want := map[string]any{"pool": true, "freeWiFi": true, "breakfastIncluded": true, "freeCancellation": true}
			if !reflect.DeepEqual(args["filters"], want) || args["sort"] != nil || args["sort_by"] != nil || args["currency"] != "USD" {
				t.Errorf("wrong native filters: %+v", args)
			}
			if !reflect.DeepEqual(args["hotel_rating"], map[string]any{"4star": true, "5star": true}) || !reflect.DeepEqual(args["review_rating"], map[string]any{"rating80": true}) {
				t.Errorf("rating filter excludes requested range: %+v", args)
			}
			if !reflect.DeepEqual(args["price_range"], map[string]any{"budgetType": "PRICE_PER_NIGHT", "minPrice": float64(50), "maxPrice": float64(101)}) {
				t.Errorf("wrong unit or inward rounding: %+v", args["price_range"])
			}
			fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{"structuredContent":{"accommodations":[]}}}`)
		}
	}))
	defer server.Close()
	client, enabled := trivagoHTTPClient, trivagoEnabled
	t.Cleanup(func() { trivagoHTTPClient, trivagoEnabled = client, enabled })
	trivagoHTTPClient = &http.Client{Transport: &rewriteTransport{target: server.URL}}
	trivagoEnabled = true
	_, err := SearchTrivago(context.Background(), "Portugal", HotelSearchOptions{
		CheckIn: "2027-01-21", CheckOut: "2027-01-24", Currency: "USD", Guests: 2,
		Amenities: []string{"pool", "free_wifi", "free_breakfast", "washer"}, FreeCancellation: true,
		MinPrice: 50.9, MaxPrice: 100.2, Stars: 4, MinRating: 8.3, Sort: "price", SortOrder: "desc",
	})
	if err != nil || calls != 1 {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}

func TestBookingNativeAmenityTokensAndSortDirection(t *testing.T) {
	u, _ := url.Parse(buildBookingSearchURL("Manila", "2027-01-21", "2027-01-24", "USD", 2, 0, HotelSearchOptions{
		Amenities: []string{"wifi", "free_wifi", "pool", "pool", "unsupported"}, Sort: "rating", SortOrder: "asc",
	}))
	q := u.Query()
	if q.Get("nflt") != "hotelfacility=96;hotelfacility=107;hotelfacility=433" || q.Get("order") != "" {
		t.Fatalf("lost exact amenity meanings or forced opposite sort: %v", q)
	}
}

func TestAgodaSortMatchesSourceMatrixAndCacheSeparatesWireOrder(t *testing.T) {
	data, err := os.ReadFile("testdata/agoda_search.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture map[string]any
	json.Unmarshal(data, &fixture)
	city := fixture["data"].(map[string]any)["citySearch"].(map[string]any)
	matrix := city["searchResult"].(map[string]any)["sortMatrix"].(map[string]any)["result"].([]any)
	for _, tc := range []struct{ sort, order, field, direction string }{
		{"price", "asc", "Price", "Asc"}, {"nightly_price", "", "Price", "Asc"},
		{"rating", "desc", "AllGuestsReviewScore", "Desc"}, {"rating", "asc", "Ranking", "Desc"},
		{"price", "desc", "Price", "Desc"}, {"expensive", "", "Price", "Desc"},
	} {
		body, err := buildAgodaSearchBody(2366, 1, HotelSearchOptions{Sort: tc.sort, SortOrder: tc.order})
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]any
		json.Unmarshal(body, &doc)
		sorting := doc["variables"].(map[string]any)["CitySearchRequest"].(map[string]any)["searchRequest"].(map[string]any)["searchCriteria"].(map[string]any)["sorting"].(map[string]any)
		if sorting["sortField"] != tc.field || sorting["sortOrder"] != tc.direction {
			t.Errorf("%s/%s: %v", tc.sort, tc.order, sorting)
		}
		found := false
		for _, row := range matrix {
			found = found || reflect.DeepEqual(row.(map[string]any)["sorting"], sorting)
		}
		// HighestPrice is additionally advertised by the current public
		// frontend, while the older fixture exposes only lowest price.
		if !found && !(tc.field == "Price" && tc.direction == "Desc") {
			t.Errorf("request sorting was not advertised by source: %+v", sorting)
		}
	}
	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.Header().Set("Content-Type", "application/json")
		w.Write(data)
	}))
	defer server.Close()
	base, enabled := agodaBaseURL, agodaEnabled
	t.Cleanup(func() { agodaBaseURL, agodaEnabled = base, enabled })
	agodaBaseURL, agodaEnabled = server.URL, true
	t.Setenv("AGODA_CITY_ID", "2366")
	ctx := WithHotelSearchCache(context.Background())
	for _, sort := range []string{"price", "", "rating", "rating"} {
		_, err := SearchAgoda(ctx, "Berlin", HotelSearchOptions{CheckIn: "2027-01-21", CheckOut: "2027-01-24", Currency: "USD", Guests: 2, Sort: sort})
		if err != nil {
			t.Fatal(err)
		}
	}
	if requests != 2 {
		t.Fatalf("cache should reuse equivalent orders and separate price/rating: %d requests", requests)
	}
}

func TestAgodaAmenityFamiliesMatchPublishedFixture(t *testing.T) {
	data, err := os.ReadFile("testdata/agoda_search.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture map[string]any
	json.Unmarshal(data, &fixture)
	city := fixture["data"].(map[string]any)["citySearch"].(map[string]any)
	groups := city["aggregation"].(map[string]any)["matrixGroupResults"].([]any)
	known := map[string]map[int]bool{}
	for _, group := range groups {
		g := group.(map[string]any)
		for _, item := range g["matrixItemResults"].([]any) {
			i := item.(map[string]any)
			key, _ := i["filterKey"].(string)
			if known[key] == nil {
				known[key] = map[int]bool{}
			}
			known[key][int(i["id"].(float64))] = true
		}
	}
	opts := HotelSearchOptions{Amenities: []string{"pool", "washer", "kitchen", "pool", "wifi", "unknown"}, FreeCancellation: true, MealPlan: true}
	body, err := buildAgodaSearchBody(2366, 1, opts)
	if err != nil {
		t.Fatal(err)
	}
	var request map[string]any
	json.Unmarshal(body, &request)
	filter := request["variables"].(map[string]any)["CitySearchRequest"].(map[string]any)["searchRequest"].(map[string]any)["filterRequest"].(map[string]any)
	ids := filter["idsFilters"].([]any)
	if len(ids) != 4 {
		t.Fatalf("expected facilities, room amenities, breakfast and cancellation separately: %+v", filter)
	}
	count := 0
	for _, value := range ids {
		entry := value.(map[string]any)
		key := entry["filterKey"].(string)
		for _, id := range entry["ids"].([]any) {
			count++
			if !known[key][int(id.(float64))] {
				t.Errorf("ID is not in source's filter namespace: %s %v", key, id)
			}
		}
	}
	if count != 5 {
		t.Fatalf("duplicate or unsupported amenities were sent: %+v", filter)
	}
}
