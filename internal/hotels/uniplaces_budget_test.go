package hotels

import (
	"fmt"
	"golang.org/x/time/rate"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestUniplacesBudgetMarketCurrency(t *testing.T) {
	for _, tc := range []struct{ location, lo, hi string }{{"Lisbon, Portugal", "135750", "165750"}, {"Lisbon, USA", "", ""}, {"London, UK", "", ""}} {
		t.Run(tc.location, func(t *testing.T) {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				q := r.URL.Query()
				if q.Get("budget-min") != tc.lo || q.Get("budget-max") != tc.hi {
					t.Errorf("query=%v", q)
				}
				fmt.Fprint(w, `<script id="__NEXT_DATA__">{"props":{"pageProps":{"offers":{"meta":{"total_found":1,"total_page_number":1},"data":[]}}}}</script>`)
			}))
			defer srv.Close()
			enabled, base, limiter := uniplacesEnabled, uniplacesBaseURL, uniplacesLimiter
			t.Cleanup(func() { uniplacesEnabled, uniplacesBaseURL, uniplacesLimiter = enabled, base, limiter })
			uniplacesEnabled, uniplacesBaseURL, uniplacesLimiter = true, srv.URL, rate.NewLimiter(rate.Inf, 1)
			_, _ = SearchUniplaces(t.Context(), tc.location, HotelSearchOptions{Currency: "EUR", MinPrice: 45.25, MaxPrice: 55.25, MaxPages: 1})
			if calls != 1 {
				t.Fatalf("calls=%d", calls)
			}
		})
	}
}
