package hotels

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
	"golang.org/x/time/rate"
)

func TestNativePriceDirectionMatchesFinalMonetaryOrder(t *testing.T) {
	if nativeHotelOrder(HotelSearchOptions{}) != "" {
		t.Fatal("implicit discovery default was replaced by an explicit native sort")
	}
	for _, key := range []string{"price", "cheapest", "nightly_price", "total_price"} {
		opts := HotelSearchOptions{Sort: key, SortOrder: "desc", CheckIn: "2027-03-01", CheckOut: "2027-03-05", Currency: "EUR"}
		if nativeHotelOrder(opts) != "expensive" || uniplacesOrder(opts) != "price_desc" || haDatedSort(nativeHotelOrder(opts)) != "highToLow" ||
			haIndexForSort(nativeHotelOrder(opts)) != "production_listings_price_high_to_low" {
			t.Errorf("%s failed to select a descending source before pagination", key)
		}
		rows := []models.HotelResult{
			{Name: "lower", Price: 100, TotalPrice: 400, Currency: "EUR"},
			{Name: "unpriced"},
			{Name: "higher", Price: 300, TotalPrice: 1200, Currency: "EUR"},
		}
		sortHotelSearch(rows, opts)
		if rows[0].Name != "higher" || rows[1].Name != "lower" || rows[2].Name != "unpriced" {
			t.Errorf("%s source/final directions differ: %+v", key, rows)
		}
	}
}

func TestOrderingControlsMatchPublishedCapabilities(t *testing.T) {
	t.Setenv("ANYPLACE_BUILD_ID", "")
	for _, source := range []string{"flatio", "spotahome", "booking", "anyplace", "agoda"} {
		for _, option := range sources.HotelSortCapabilities(source).UpstreamOrders {
			opts := HotelSearchOptions{Sort: option.Sort, SortOrder: option.SortOrder}
			var got string
			switch source {
			case "flatio":
				got = flatioParams(opts).Get("f[order]")
			case "spotahome":
				u, _ := url.Parse(spotahomeDataURL("berlin", 1, opts))
				got = u.Query().Get("sortBy")
			case "booking":
				u, _ := url.Parse(buildBookingSearchURL("Berlin", "2027-03-01", "2027-03-05", "EUR", 2, 0, opts))
				got = u.Query().Get("order")
			case "anyplace":
				got, _ = anyplaceNativeFilter("san-francisco", opts)["orderBy"].(string)
			case "agoda":
				order := agodaSearchSorting(opts)
				got = order["sortField"].(string) + "/" + order["sortOrder"].(string)
			}
			if got != option.SourceOrder {
				t.Errorf("%s %s/%s advertised %q but sent %q", source, option.Sort, option.SortOrder, option.SourceOrder, got)
			}
		}
	}
}

func TestUnsupportedSourceDirectionsDoNotSendOppositeOrder(t *testing.T) {
	for _, opts := range []HotelSearchOptions{
		{Sort: "price", SortOrder: "desc"}, {Sort: "cheapest", SortOrder: "desc"},
		{Sort: "nightly_price", SortOrder: "desc"}, {Sort: "total_price", SortOrder: "desc"},
		{Sort: "rating", SortOrder: "asc"}, {Sort: "newest", SortOrder: "asc"},
	} {
		spot, _ := url.Parse(spotahomeDataURL("berlin", 1, opts))
		booking, _ := url.Parse(buildBookingSearchURL("Berlin", "2027-03-01", "2027-03-05", "EUR", 2, 0, opts))
		if flatioParams(opts).Has("f[order]") || spot.Query().Has("sortBy") || booking.Query().Has("order") {
			t.Errorf("unsupported direction sent a contradictory native order: %+v", opts)
		}
	}
}

func TestFlatioNewestOrderPrecedesSourcePageLimit(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Query().Get("f[order]") != "newest" || r.URL.Query().Has("page") {
			t.Errorf("did not request newest on the first bounded page: %v", r.URL)
		}
		_, _ = fmt.Fprint(w, `<link rel="next" href="/s/Lisbon?f%5Border%5D=newest&page=2"/>
		<script type="application/ld+json">{"@graph":[{"@type":"ItemList","itemListElement":[
		 {"item":{"url":"https://www.flatio.com/rent/apartment/31-lisbon","offers":{"price":300,"priceCurrency":"EUR"}}},
		 {"item":{"url":"https://www.flatio.com/rent/apartment/32-lisbon","offers":{"price":100,"priceCurrency":"EUR"}}}
		 ]}]}</script>`)
	}))
	t.Cleanup(srv.Close)
	enabled, base, client, limiter := flatioEnabled, flatioBaseURL, flatioClient, flatioLimiter
	flatioEnabled, flatioBaseURL, flatioClient, flatioLimiter = true, srv.URL, srv.Client(), rate.NewLimiter(rate.Inf, 1)
	t.Cleanup(func() { flatioEnabled, flatioBaseURL, flatioClient, flatioLimiter = enabled, base, client, limiter })
	coverage := &hotelPageCoverage{}
	rows, err := SearchFlatio(t.Context(), "Lisbon", HotelSearchOptions{Sort: "newest", MaxPages: 1, pageCoverage: coverage})
	if err != nil || calls != 1 || len(rows) != 2 || rows[0].HotelID != "31" || rows[1].HotelID != "32" || coverage.reason != "page_limit" {
		t.Fatalf("source order/cap was lost: rows=%v calls=%d reason=%s err=%v", rows, calls, coverage.reason, err)
	}
}

func TestSpotahomeNewestOrderPrecedesSourcePageLimit(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Query().Get("sortBy") != "recentlyListed" || r.URL.Query().Has("page") {
			t.Errorf("did not request recency on the first bounded page: %v", r.URL)
		}
		_, _ = fmt.Fprint(w, spotahomeDatedFixture("31", "2027-03-01", 1000))
	}))
	t.Cleanup(srv.Close)
	enabled, base, client, limiter := spotahomeEnabled, spotahomeBaseURL, spotahomeClient, spotahomeLimiter
	spotahomeEnabled, spotahomeBaseURL, spotahomeClient, spotahomeLimiter = true, srv.URL, srv.Client(), rate.NewLimiter(rate.Inf, 1)
	t.Cleanup(func() {
		spotahomeEnabled, spotahomeBaseURL, spotahomeClient, spotahomeLimiter = enabled, base, client, limiter
	})
	coverage := &hotelPageCoverage{}
	rows, err := SearchSpotahome(t.Context(), "Lisbon", HotelSearchOptions{Sort: "newest", CheckIn: "2027-03-01", CheckOut: "2027-04-01", MaxPages: 1, pageCoverage: coverage})
	if err != nil || calls != 1 || len(rows) != 1 || rows[0].HotelID != "31" || coverage.reason != "page_limit" {
		t.Fatalf("source order/cap was lost: rows=%v calls=%d reason=%s err=%v", rows, calls, coverage.reason, err)
	}
}

func TestNonComparableSourceOrdersArePreservedLocally(t *testing.T) {
	for _, order := range []string{"newest", "recent", "popularity", "recommended"} {
		rows := []models.HotelResult{{Name: "source first", Price: 200}, {Name: "source second", Price: 100}}
		sortHotelSearch(rows, HotelSearchOptions{Sort: order})
		if !slices.Equal([]string{rows[0].Name, rows[1].Name}, []string{"source first", "source second"}) {
			t.Errorf("%s was silently replaced by cheapest: %+v", order, rows)
		}
	}
}
