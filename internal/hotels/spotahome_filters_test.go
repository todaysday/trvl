package hotels

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
	"golang.org/x/time/rate"
)

func TestSpotahomePriceAliasesReachSourceBeforePageCap(t *testing.T) {
	for _, sort := range []string{"", "price", "cheapest", "nightly_price", "total_price"} {
		u, _ := url.Parse(spotahomeDataURL("lisbon", 1, HotelSearchOptions{Sort: sort}))
		if u.Query().Get("sortBy") != "bestPrice" {
			t.Errorf("%s did not request source price ranking: %v", sort, u)
		}
	}
	for _, opts := range []HotelSearchOptions{{Sort: "total_price", SortOrder: "desc"}, {Sort: "recommended"}, {Sort: "rating"}} {
		u, _ := url.Parse(spotahomeDataURL("lisbon", 1, opts))
		if u.Query().Get("sortBy") == "bestPrice" {
			t.Errorf("claimed an ascending source sort for %+v", opts)
		}
	}
}

func TestSpotahomeKeepsActiveSourceOrder(t *testing.T) {
	data := map[string]any{
		"initialHomecards":      map[string]any{"1": map[string]any{"id": "1"}, "2": map[string]any{"id": "2"}},
		"initialMarkerList":     []any{map[string]any{"id": float64(2)}, map[string]any{"id": float64(1)}},
		"recommendedOtherDates": []any{map[string]any{"id": "cheap-unrelated", "displayPrice": "1"}},
	}
	cards, ok := spotahomePageCards(data)
	if !ok || len(cards) != 2 || cards[0]["id"] != "2" || cards[1]["id"] != "1" {
		t.Fatalf("lost source order or imported other-date card: %v", cards)
	}
	if _, _, err := parseSpotahomePage([]byte(`[{}]`), "lisbon", ""); err == nil {
		t.Fatal("unknown source shape was silently accepted as no inventory")
	}
}

func TestSpotahomeContinuesPastLocallyFilteredPage(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 2 && r.URL.Query().Get("page") != "2" {
			t.Errorf("did not advance source page: %v", r.URL)
		}
		var flat []any
		_ = json.Unmarshal([]byte(spotahomeDatedFixture(fmt.Sprint(calls), "2027-03-01", 1000)), &flat)
		card := flat[12].(map[string]any)
		card["_23"], card["_25"], card["_27"] = 24, 26, 28
		flat = append(flat, "numberOfBedrooms", calls, "numberOfBathrooms", 2, "isInstantBooking", true)
		_ = json.NewEncoder(w).Encode(flat)
	}))
	t.Cleanup(srv.Close)
	enabled, base, client, limiter := spotahomeEnabled, spotahomeBaseURL, spotahomeClient, spotahomeLimiter
	spotahomeEnabled, spotahomeBaseURL, spotahomeClient, spotahomeLimiter = true, srv.URL, srv.Client(), rate.NewLimiter(rate.Inf, 1)
	t.Cleanup(func() {
		spotahomeEnabled, spotahomeBaseURL, spotahomeClient, spotahomeLimiter = enabled, base, client, limiter
	})
	coverage := &hotelPageCoverage{}
	rows, err := SearchSpotahome(t.Context(), "Lisbon", HotelSearchOptions{CheckIn: "2027-03-01", CheckOut: "2027-04-01", Guests: 2,
		MinBedrooms: 2, MinBathrooms: 2, InstantBook: true, MaxPages: 3, Sort: "total_price", pageCoverage: coverage})
	if err != nil || calls != 2 || len(rows) != 1 || rows[0].HotelID != "2" || rows[0].PriceBasis != models.PriceBasisMonthly || coverage.reason != "" {
		t.Fatalf("bad layout/paging/price: rows=%v calls=%d reason=%s err=%v", rows, calls, coverage.reason, err)
	}
}
