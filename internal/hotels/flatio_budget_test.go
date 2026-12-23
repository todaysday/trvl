package hotels

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFlatioBudgetMarketCurrency(t *testing.T) {
	for _, tc := range []struct{ location, lo, hi string }{{"Berlin, Germany", "45", "56"}, {"Berlin, USA", "", ""}, {"Prague, Czechia", "", ""}} {
		t.Run(tc.location, func(t *testing.T) {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				q := r.URL.Query()
				if q.Get("f[priceFrom]") != tc.lo || q.Get("f[priceTo]") != tc.hi {
					t.Errorf("query=%v", q)
				}
				fmt.Fprint(w, `<html></html>`)
			}))
			defer srv.Close()
			enabled, base, client := flatioEnabled, flatioBaseURL, flatioClient
			t.Cleanup(func() { flatioEnabled, flatioBaseURL, flatioClient = enabled, base, client })
			flatioEnabled, flatioBaseURL, flatioClient = true, srv.URL, srv.Client()
			_, _ = SearchFlatio(t.Context(), tc.location, HotelSearchOptions{Currency: "EUR", MinPrice: 45.25, MaxPrice: 55.25, MaxPages: 1})
			if calls != 1 {
				t.Fatalf("calls=%d", calls)
			}
		})
	}
}
