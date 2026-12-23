package hotels

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"golang.org/x/time/rate"
)

func TestTrivagoPriceBands(t *testing.T) {
	oldLimiter := trivagoLimiter
	trivagoLimiter = rate.NewLimiter(rate.Inf, 1)
	defer func() { trivagoLimiter = oldLimiter }()
	for _, tc := range []struct {
		name         string
		min, max     float64
		limit, broad int
		full         string
		fail         int
		want         []string
		partial      bool
	}{
		{"below threshold", 100, 110, 0, 24, "", 0, []string{"100-110"}, false},
		{"nested", 100, 110, 0, 25, "104-106", 0, []string{"100-110", "100-102", "102-104", "104-106", "104-105", "105-106", "106-108", "108-110"}, false},
		{"saturated leaf", 104, 106, 0, 25, "104-105", 0, []string{"104-106", "104-105", "105-106"}, true},
		{"short last", 100, 105, 0, 25, "", 0, []string{"100-105", "100-102", "102-104", "104-105"}, false},
		{"explicit limit", 100, 110, 1, 25, "", 0, []string{"100-110"}, true},
		{"failure", 100, 110, 0, 25, "", 2, []string{"100-110", "100-102"}, true},
		{"rounded duplicate", 100.2, 102.2, 0, 25, "", 0, []string{"100-103", "100-102", "101-103"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req trivagoRPCRequest
				_ = json.NewDecoder(r.Body).Decode(&req)
				switch req.Method {
				case "initialize":
					w.Header().Set("Mcp-Session-Id", "test")
					fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
				case "tools/list":
					w.Write(readTrivagoFixture(t, "trivago_tools_list.json"))
				case "tools/call":
					b, _ := json.Marshal(req.Params)
					var p trivagoToolCallParams
					_ = json.Unmarshal(b, &p)
					band := p.Arguments["price_range"].(map[string]any)
					low, _ := band["minPrice"].(float64)
					high, _ := band["maxPrice"].(float64)
					name := fmt.Sprintf("%.0f-%.0f", low, high)
					calls = append(calls, name)
					if tc.fail == len(calls) {
						http.Error(w, "failure", 500)
						return
					}
					count := 1
					if len(calls) == 1 {
						count = tc.broad
					}
					if name == tc.full {
						count = 25
					}
					cards := make([]map[string]any, count)
					for i := range cards {
						cards[i] = map[string]any{"accommodation_id": fmt.Sprint(i), "accommodation_name": fmt.Sprintf("Hotel %d", i), "currency": "USD", "price_per_night": "100"}
					}
					cards[0]["deals"] = []map[string]any{{"advertiser": fmt.Sprintf("seller-%d", len(calls)), "currency": "USD", "price_per_night": "100", "deal_url": "https://example.com/booking"}}
					if count == 25 {
						cards[24]["accommodation_name"] = ""
					}
					response := map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"structuredContent": map[string]any{"accommodations": cards}}}
					_ = json.NewEncoder(w).Encode(response)
				}
			}))
			defer srv.Close()
			client, enabled := trivagoHTTPClient, trivagoEnabled
			defer func() { trivagoHTTPClient, trivagoEnabled = client, enabled }()
			trivagoHTTPClient = &http.Client{Transport: &rewriteTransport{target: srv.URL}}
			trivagoEnabled = true
			coverage := &hotelPageCoverage{}
			rows, err := SearchTrivago(context.Background(), "Paris", HotelSearchOptions{CheckIn: "2027-03-01", CheckOut: "2027-03-08", Currency: "USD", MinPrice: tc.min, MaxPrice: tc.max, MaxPages: tc.limit, pageCoverage: coverage})
			if err != nil {
				t.Fatal(err)
			}
			if tc.name == "nested" && (len(rows) == 0 || len(rows[0].Sources) != len(calls)) {
				t.Fatalf("seller rates lost: %+v", rows)
			}
			if !reflect.DeepEqual(calls, tc.want) {
				t.Fatalf("calls %v, want %v", calls, tc.want)
			}
			if (coverage.reason != "") != tc.partial {
				t.Fatalf("coverage %q", coverage.reason)
			}
		})
	}
}
