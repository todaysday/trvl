package hotels

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"golang.org/x/time/rate"
)

// A minimal public search loader. The card shows a range, the matching
// map marker gives the price for the chosen month.
func spotahomeDatedFixture(id, matched string, price int) string {
	return fmt.Sprintf(`[{"_1":2},"marketplace-search-with-filters",{"_3":4},"data",{"_5":6,"_7":8,"_9":10},
 "paginatedCount",2,"initialMarkerList",[11],"initialHomecards",[12],
 {"_13":14,"_15":16,"_17":18},{"_13":14,"_19":20,"_21":22},
 "id",%q,"minimumPrice",%d,"matchedMoveIn",%q,"displayPrice","900-3000","currencyIsoCode","EUR"]`, id, price, matched)
}
func TestSpotahomeDatedRange(t *testing.T) {
	raw := []byte(spotahomeDatedFixture("123", "2027-03-01", 1250))
	rows, _, err := parseSpotahomePage(raw, "lisbon", "2027-03-01")
	if err != nil || len(rows) != 1 || rows[0].Price != 1250 || rows[0].Currency != "EUR" || rows[0].Sources[0].Price != 1250 {
		t.Fatalf("dated rent: %+v %v", rows, err)
	}
	if rows, _, err := parseSpotahomePage(raw, "lisbon", "2027-04-01"); err != nil || len(rows) != 0 {
		t.Fatalf("wrong month: %+v %v", rows, err)
	}
	if rows, err := parseSpotahomeData(raw, "lisbon"); err != nil || len(rows) != 1 || rows[0].Price != 900 {
		t.Fatalf("range: %+v %v", rows, err)
	}
}
func TestSpotahomeSearchPricesBeforePageCap(t *testing.T) {
	enabled, base, client, limiter := spotahomeEnabled, spotahomeBaseURL, spotahomeClient, spotahomeLimiter
	t.Cleanup(func() {
		spotahomeEnabled, spotahomeBaseURL, spotahomeClient, spotahomeLimiter = enabled, base, client, limiter
	})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("move-in") != "2027-03-01" || q.Get("move-out") != "2027-04-01" ||
			q.Get("flexibleMoveIn") != "0" || q.Get("flexibleMoveOut") != "0" || q.Get("sortBy") != "bestPrice" || q.Get("tenants") != "2" {
			t.Errorf("wrong query %v", q)
		}
		switch q.Get("page") {
		case "":
			fmt.Fprint(w, spotahomeDatedFixture("123", "2027-03-01", 1250))
		case "2":
			fmt.Fprint(w, spotahomeDatedFixture("124", "2027-03-01", 1000))
		default:
			t.Errorf("unexpected page %v", q)
		}
	}))
	defer server.Close()
	spotahomeEnabled, spotahomeBaseURL, spotahomeClient, spotahomeLimiter = true, server.URL, server.Client(), rate.NewLimiter(rate.Inf, 1)
	opts := HotelSearchOptions{CheckIn: "2027-03-01", CheckOut: "2027-03-23", StayTerm: StayAuto, Guests: 2, Sort: "price", pageCoverage: &hotelPageCoverage{}}
	rows, err := SearchSpotahome(context.Background(), "Lisbon", opts)
	if err != nil || len(rows) != 1 || opts.pageCoverage.reason != "page_limit" {
		t.Fatalf("first page: %+v, %v, %q", rows, err, opts.pageCoverage.reason)
	}
	opts.MaxPages = 3
	opts.pageCoverage.reason = ""
	rows, err = SearchSpotahome(context.Background(), "Lisbon", opts)
	if err != nil || len(rows) != 2 || rows[0].Price != 1000 || rows[1].Price != 1250 || opts.pageCoverage.reason != "" {
		t.Fatalf("all pages: %+v, %v, %q", rows, err, opts.pageCoverage.reason)
	}
}
