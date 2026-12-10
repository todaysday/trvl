package flights

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/batchexec"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

func TestGoogleRequestCurrencyAndMarket(t *testing.T) {
	for _, tc := range []struct{ currency, gl, curr string }{{"USD", "US", "USD"}, {"", "", ""}} {
		t.Run(tc.currency, func(t *testing.T) {
			seen := make(chan bool, 1)
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				if q.Get("curr") != tc.curr || q.Get("gl") != tc.gl {
					t.Errorf("outgoing query: %v", q)
				}
				select {
				case seen <- true:
				default:
				}
				w.WriteHeader(http.StatusBadRequest)
			}))
			defer ts.Close()
			_, _ = searchGoogleFlightsWithClient(context.Background(), batchexec.NewTestClient(ts.URL), "AMS", "HEL", "2027-01-07", SearchOptions{Adults: 1, Currency: tc.currency})
			select {
			case <-seen:
			default:
				t.Fatal("no outgoing search")
			}
		})
	}
}

func TestComposedSearchInheritsMCPRequestCurrency(t *testing.T) {
	for _, tc := range []struct {
		ctx            context.Context
		currency, want string
	}{
		{sources.WithUSDQuotes(context.Background()), "", "USD"},
		{sources.WithUSDQuotes(context.Background()), "GBP", "GBP"},
		{context.Background(), "", ""},
	} {
		called := false
		_, err := SearchFlights(tc.ctx, "AMS", "HEL", "2027-01-07", SearchOptions{Currency: tc.currency, SearchOverride: func(_ context.Context, _, _, _ string, o SearchOptions) (*models.FlightSearchResult, error) {
			called = true
			if o.Currency != tc.want {
				t.Errorf("currency=%q, want %q", o.Currency, tc.want)
			}
			return &models.FlightSearchResult{Success: true}, nil
		}})
		if err != nil || !called {
			t.Fatalf("search missing: %v", err)
		}
	}
}
