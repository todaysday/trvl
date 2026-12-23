package hotels

import (
	"fmt"
	"golang.org/x/time/rate"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSpotahomeBudgetMarketCurrency(t *testing.T) {
	for _, tc := range []struct{ location, budget string }{{"Berlin, Germany", "1357-1658"}, {"Lisbon, Portugal", "1357-1658"}, {"Berlin, USA", ""}, {"London, UK", ""}} {
		t.Run(tc.location, func(t *testing.T) {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.URL.Query().Get("budget") != tc.budget {
					t.Errorf("query=%v", r.URL.Query())
				}
				fmt.Fprint(w, spotahomeDatedFixture("123", "2027-03-01", 1500))
			}))
			defer srv.Close()
			enabled, base, client, limiter := spotahomeEnabled, spotahomeBaseURL, spotahomeClient, spotahomeLimiter
			t.Cleanup(func() {
				spotahomeEnabled, spotahomeBaseURL, spotahomeClient, spotahomeLimiter = enabled, base, client, limiter
			})
			spotahomeEnabled, spotahomeBaseURL, spotahomeClient, spotahomeLimiter = true, srv.URL, srv.Client(), rate.NewLimiter(rate.Inf, 1)
			_, err := SearchSpotahome(t.Context(), tc.location, HotelSearchOptions{Currency: "EUR", MinPrice: 45.25, MaxPrice: 55.25, MaxPages: 2, CheckIn: "2027-03-01", CheckOut: "2027-04-01"})
			if err != nil || calls != 2 {
				t.Fatalf("calls=%d err=%v", calls, err)
			}
		})
	}
}
