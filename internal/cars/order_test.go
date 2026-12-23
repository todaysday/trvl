package cars

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestCarResultWaitsForCompletedSnapshot(t *testing.T) {
	var polls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if polls.Add(1) == 1 {
			_, _ = w.Write([]byte(`{"status":"incomplete","offers":[{"name":"first","total":80}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"status":"complete","offers":[{"name":"first","total":75,"currency":"EUR"},{"name":"last","total":20,"currency":"EUR"}]}`))
	}))
	defer server.Close()
	restore := setSkyscannerBaseURLForTest(server.URL)
	defer restore()
	opts := SearchOptions{Currency: "EUR"}
	rows, err := pollSkyscannerSession(context.Background(), "fixture", "test", opts)
	if err != nil {
		t.Fatal(err)
	}
	rows = filterAndSortOffers(rows, opts)
	if polls.Load() != 2 || len(rows) != 2 || rows[0].VehicleName != "last" || rows[1].Price != 75 {
		t.Fatalf("polls=%d offers=%+v", polls.Load(), rows)
	}
}

func TestCarOffersFilterDedupAndSort(t *testing.T) {
	yes, alsoYes, no := true, true, false
	rows := []models.CarOffer{
		{Currency: "JPY", Price: 1},
		{Currency: "EUR", Price: 3, Seats: 1},
		{Currency: "EUR", Price: 90},
		{Currency: "EUR", Price: 40, FreeCancellation: &yes},
		{Currency: "EUR", Price: 40, FreeCancellation: &alsoYes, Freshness: "later"},
		{Currency: "EUR", Price: 40, FreeCancellation: &no},
		{Currency: "EUR", Price: 20},
	}
	opts := SearchOptions{Passengers: 2, Currency: "EUR"}
	got := filterAndSortOffers(rows, opts)
	if len(got) != 5 || got[0].Price != 20 || got[4].Currency != "JPY" {
		t.Fatalf("wrong ranking: %+v", got)
	}
	opts.MaxPrice = 50
	got = filterAndSortOffers(got, opts)
	if len(got) != 3 || got[0].Price != 20 || *got[1].FreeCancellation == *got[2].FreeCancellation {
		t.Fatalf("wrong budget/dedup: %+v", got)
	}
}

func TestCarSessionRequestsUSDAndPreservesQuotedCurrency(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/search/create" {
			var payload struct {
				Currency string `json:"currency"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload.Currency != "USD" {
				t.Errorf("bad search currency %q err=%v", payload.Currency, err)
			}
			_, _ = w.Write([]byte(`{"sessionId":"abc"}`))
			return
		}
		_, _ = w.Write([]byte(`{"status":"complete","offers":[{"name":"Compact","price":{"amount":90,"currency":"GBP"}}]}`))
	}))
	defer srv.Close()
	restore := setSkyscannerBaseURLForTest(srv.URL)
	defer restore()
	ctx := context.Background()
	opts := SearchOptions{Currency: "USD"}
	session, err := createSkyscannerSession(ctx, "fixture", opts)
	if err != nil || session != "abc" {
		t.Fatalf("session=%q: %v", session, err)
	}
	rows, err := pollSkyscannerSession(ctx, "fixture", session, opts)
	if err != nil || len(rows) != 1 || rows[0].Currency != "GBP" || rows[0].Price != 90 {
		t.Fatalf("currency relabeled: %+v err=%v", rows, err)
	}
	opts.MaxPrice = 100
	if got := filterAndSortOffers(rows, opts); len(got) != 0 {
		t.Fatalf("foreign currency compared as USD %+v", got)
	}
}

func TestCarUnknownAndForeignPricesFollowComparable(t *testing.T) {
	rows := []models.CarOffer{
		{VehicleName: "unknown"},
		{VehicleName: "foreign", Price: 1, Currency: "JPY"},
		{VehicleName: "expensive", Price: 90, Currency: "EUR"},
		{VehicleName: "cheap", Price: 20, Currency: "EUR"},
	}
	got := filterAndSortOffers(rows, SearchOptions{Currency: "EUR"})
	if len(got) != 4 || got[0].VehicleName != "cheap" || got[1].VehicleName != "expensive" {
		t.Fatalf("ranking: %+v", got)
	}
	if offer, ok := normalizeCarOffer(map[string]any{"name": "unpriced"}, SearchOptions{Currency: "EUR"}); !ok || offer.Price != 0 || offer.Currency != "" {
		t.Fatalf("unknown quote: %+v, %v", offer, ok)
	}
}
