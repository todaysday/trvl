package destinations

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestSearchRates(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(503) }))
	defer srv.Close()
	old := exchangeRateAPIURL
	exchangeRateAPIURL = srv.URL
	defer func() { exchangeRateAPIURL = old; seedCurrencyCache(nil) }()
	seedCurrencyCache(nil)
	ctx := WithSearchRates(t.Context())
	if n, c := ConvertCurrency(ctx, 2, "USD", "USD"); n != 2 || c != "USD" || calls.Load() != 0 {
		t.Fatal(n, c)
	}
	seedCurrencyCache(map[string]float64{"USD": 2, "GBP": 0.5})
	for _, tc := range []struct {
		from, to string
		want     float64
	}{{"USD", "EUR", 5}, {"EUR", "USD", 20}, {"GBP", "USD", 40}} {
		if n, c := ConvertCurrency(ctx, 10, tc.from, tc.to); n != tc.want || c != tc.to {
			t.Fatal(n, c)
		}
		seedCurrencyCache(map[string]float64{"USD": 4})
	}
	currencyCache.Lock()
	currencyCache.fetched = time.Now().Add(-7 * time.Hour)
	currencyCache.Unlock()
	stale := WithSearchRates(t.Context())
	for range 2 {
		if n, c := ConvertCurrency(stale, 10, "USD", "EUR"); n != 10 || c != "USD" {
			t.Fatal(n, c)
		}
	}
	if calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
}
