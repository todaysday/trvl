package hotels

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"golang.org/x/time/rate"
)

func TestBluegroundBudgetAndFullCatalogue(t *testing.T) {
	var offsets []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/sp" {
			fmt.Fprint(w, `<script>window.__INITIAL_STATE__={"configuration":{"initialData":{"location":{"marketCode":"ATH","placeId":"ath"}}}};</script>`)
			return
		}
		q := r.URL.Query()
		if q.Get("priceFrom") != "1500" || q.Get("priceTo") != "3000" || q.Get("totalMonthly") != "true" {
			t.Errorf("query: %v", q)
		}
		offsets = append(offsets, q.Get("offset"))
		switch q.Get("offset") {
		case "0":
			fmt.Fprint(w, bgCatalogue(0, 1, bgAthens314))
		case "1":
			fmt.Fprint(w, bgCatalogue(1, 3, bgAthens813))
		default:
			fmt.Fprint(w, bgCatalogue(2, 3))
		}
	}))
	defer srv.Close()
	enabled, base, client, limiter := bluegroundEnabled, bluegroundBaseURL, bluegroundClient, bluegroundLimiter
	bluegroundEnabled, bluegroundBaseURL, bluegroundClient, bluegroundLimiter = true, srv.URL, srv.Client(), rate.NewLimiter(rate.Inf, 1)
	defer func() {
		bluegroundEnabled, bluegroundBaseURL, bluegroundClient, bluegroundLimiter = enabled, base, client, limiter
	}()
	coverage := &hotelPageCoverage{}
	rows, err := SearchBlueground(context.Background(), "Athens", HotelSearchOptions{CheckIn: "2027-03-01", CheckOut: "2027-04-01", Currency: "USD", MinPrice: 50, MaxPrice: 100, pageCoverage: coverage})
	if err != nil || len(rows) != 2 || fmt.Sprint(offsets) != "[0 1 2]" || coverage.reason != "catalogue_shortfall" {
		t.Fatalf("rows=%d offsets=%v coverage=%q err=%v", len(rows), offsets, coverage.reason, err)
	}
}

func TestWunderflatsBudgetShortfallBands(t *testing.T) {
	var requests []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		requests = append(requests, q.Get("minPrice")+"-"+q.Get("maxPrice")+":"+q.Get("page"))
		if q.Get("minPrice") == "1350" && q.Get("maxPrice") == "1650" && q.Get("page") == "1" {
			http.NotFound(w, r)
			return
		}
		id := q.Get("minPrice") + "-" + q.Get("maxPrice")
		total := 1
		if q.Get("maxPrice") == "1650" && q.Get("minPrice") == "1350" {
			total = 2
		}
		page, _ := strconv.Atoi(q.Get("page"))
		body, _ := json.Marshal(map[string]any{"pageData": map[string]any{"listingResults": map[string]any{"page": page, "total": total, "items": []any{map[string]any{"_id": id, "price": 150000, "currency": "EUR"}}}}})
		fmt.Fprintf(w, `<script id="data-hydrant">%s</script>`, body)
	}))
	defer srv.Close()
	enabled, base, client, limiter := wunderflatsEnabled, wunderflatsBaseURL, wunderflatsHTTPClient, wunderflatsLimiter
	wunderflatsEnabled, wunderflatsBaseURL, wunderflatsHTTPClient, wunderflatsLimiter = true, srv.URL, srv.Client(), rate.NewLimiter(rate.Inf, 1)
	defer func() {
		wunderflatsEnabled, wunderflatsBaseURL, wunderflatsHTTPClient, wunderflatsLimiter = enabled, base, client, limiter
	}()
	coverage := &hotelPageCoverage{}
	rows, err := SearchWunderflats(context.Background(), "Berlin", HotelSearchOptions{Currency: "EUR", MinPrice: 45, MaxPrice: 55, pageCoverage: coverage})
	want := "[1350-1650:0 1350-1650:1 1350-1410:0 1410-1470:0 1470-1530:0 1530-1590:0 1590-1650:0]"
	if err != nil || len(rows) != 6 || fmt.Sprint(requests) != want || coverage.reason != "catalogue_shortfall" {
		t.Fatalf("rows=%d requests=%v coverage=%q err=%v", len(rows), requests, coverage.reason, err)
	}
}

func TestWunderflatsCompleteAndRateLimit(t *testing.T) {
	for _, tc := range []struct {
		name                string
		truncate            bool
		wantCalls, wantRows int
		reason              string
	}{
		{"complete", false, 1, 1, ""},
		{"rate limit stops remaining bands", true, 4, 2, "page_failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if tc.truncate && calls == 2 {
					http.NotFound(w, r)
					return
				}
				if tc.truncate && calls == 4 {
					http.Error(w, "limited", http.StatusTooManyRequests)
					return
				}
				total := 1
				if tc.truncate && calls == 1 {
					total = 3
				}
				id := fmt.Sprintf("id%d", calls)
				body, _ := json.Marshal(map[string]any{"pageData": map[string]any{"listingResults": map[string]any{"page": 0, "total": total, "items": []any{map[string]any{"_id": id, "price": 150000, "currency": "EUR"}}}}})
				fmt.Fprintf(w, `<script id="data-hydrant">%s</script>`, body)
			}))
			defer srv.Close()
			enabled, base, client, limiter := wunderflatsEnabled, wunderflatsBaseURL, wunderflatsHTTPClient, wunderflatsLimiter
			wunderflatsEnabled, wunderflatsBaseURL, wunderflatsHTTPClient, wunderflatsLimiter = true, srv.URL, srv.Client(), rate.NewLimiter(rate.Inf, 1)
			defer func() {
				wunderflatsEnabled, wunderflatsBaseURL, wunderflatsHTTPClient, wunderflatsLimiter = enabled, base, client, limiter
			}()
			coverage := &hotelPageCoverage{}
			rows, err := SearchWunderflats(context.Background(), "Berlin", HotelSearchOptions{Currency: "EUR", MinPrice: 45, MaxPrice: 55, pageCoverage: coverage})
			if err != nil || calls != tc.wantCalls || len(rows) != tc.wantRows || coverage.reason != tc.reason {
				t.Fatalf("rows=%d calls=%d coverage=%q err=%v", len(rows), calls, coverage.reason, err)
			}
		})
	}
}
