package hotels

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
	"golang.org/x/time/rate"
)

func landingCatalogStub(t *testing.T, reply func(*http.Request) (int, string)) {
	t.Helper()
	enabled, client, limiter := landingEnabled, landingHTTPClient, landingLimiter
	t.Cleanup(func() {
		landingEnabled, landingHTTPClient, landingLimiter = enabled, client, limiter
	})
	landingEnabled = true
	landingLimiter = rate.NewLimiter(rate.Inf, 1)
	landingHTTPClient = &http.Client{Transport: destinationScopeRoundTripper(func(req *http.Request) (*http.Response, error) {
		status, body := reply(req)
		return &http.Response{
			StatusCode: status, Request: req,
			Body: io.NopCloser(strings.NewReader(body)),
		}, nil
	})}
}

func landingCatalogHTML(data string) string {
	return `<script type="application/json" id="__NEXT_DATA__">{"buildId":"build-123",
	"props":{"pageProps":{"serverQuery":{"market":"austin-tx"},"serverData":` + data + `}}}</script>`
}

// On a closed month the nominal monthly_rent can actually be nightly.
const landingMarchHome = `{"id":1419356,"slug":"apartment-in-leander-tx-the-chloe-leander-3215a2",
	"name":"The Chloe Leander 3215","monthly":false,"minimum_nightly_stay":2,
	"duration_label":"/night","price":53,"monthly_rent":53,"display_price_label":" for 31 nights",
	"display_price_with_discount":2212,"display_price_without_discount":2290,
	"start_date_or_first_available_start_date":"2027-03-01",
	"end_date_or_first_available_end_date":"2027-04-01"}`

func TestLandingDatedCatalogUsesOneRequestForMonth(t *testing.T) {
	calls := 0
	landingCatalogStub(t, func(req *http.Request) (int, string) {
		calls++
		q := req.URL.Query()
		if req.URL.Path != "/s/austin/apartments/furnished" || q.Get("sortBy") != "price_asc" ||
			q.Get("startDate") != "2027-03-01" || q.Get("endDate") != "2027-04-01" {
			t.Fatalf("wrong catalog request %v", req.URL)
		}
		return 200, landingCatalogHTML(`{"duration_label":"night","current_page":1,"total_pages":13,
			"home_groups":[{"key":"main","homes":[` + landingMarchHome + `]},
			{"key":"available_in_the_future","homes":[` + landingMarchHome + `]},
			{"key":"additional_homes","homes":[` + landingMarchHome + `]}]}`)
	})
	opts := HotelSearchOptions{CheckIn: "2027-03-01", CheckOut: "2027-03-23", Guests: 2, StayTerm: StayAuto,
		Sort: "total_price", pageCoverage: &hotelPageCoverage{}}
	rows, err := SearchLanding(context.Background(), "Austin", opts)
	if err != nil || len(rows) != 1 || calls != 1 || opts.pageCoverage.reason != "page_limit" {
		t.Fatalf("rows=%d calls=%d limited=%s err=%v", len(rows), calls, opts.pageCoverage.reason, err)
	}
	rows, _ = applyStayTerm(rows, opts)
	annotateMonthlyRows(rows, opts)
	h := rows[0]
	if h.Price != 2212 || h.Currency != "USD" || h.PriceBasis != models.PriceBasisMonthly ||
		h.MinStayNights != 2 || h.NightlyPrice != 0 || h.TotalPrice != 0 ||
		h.PriceConfidence != models.PriceConfidenceUnverified || len(h.PriceWarnings) == 0 ||
		h.Sources[0].Price != h.Price || h.Sources[0].PriceBasis != h.PriceBasis ||
		h.MonthlyOption == nil || h.MonthlyOption.RequestedNights != 22 || h.MonthlyOption.RentalNights != 31 ||
		h.MonthlyOption.ComparisonTotal != 2212 || h.MonthlyOption.EffectiveNightlyPrice != 100.55 {
		t.Fatalf("wrong monthly comparison %+v", h)
	}
}

func TestLandingPagesKeepOrderingAndDropDuplicates(t *testing.T) {
	calls := 0
	landingCatalogStub(t, func(req *http.Request) (int, string) {
		calls++
		q := req.URL.Query()
		if q.Get("sortBy") != "price_desc" || q.Get("endDate") != "2027-05-01" {
			t.Fatalf("lost search context %v", req.URL)
		}
		homes := `{"id":1,"slug":"one","monthly":true,"price":3000,"display_price_with_discount":3100,
			"start_date_or_first_available_start_date":"2027-03-01","end_date_or_first_available_end_date":"2027-05-01"}`
		if calls == 2 {
			if req.URL.Path != "/s/austin-tx/apartments/furnished" || q.Get("page") != "2" {
				t.Fatalf("non-canonical next page %v", req.URL)
			}
			homes += `,{"id":2,"slug":"two","monthly":true,"price":2999,"display_price_with_discount":3400,
				"start_date_or_first_available_start_date":"2027-03-01","end_date_or_first_available_end_date":"2027-05-01"}`
		}
		return 200, landingCatalogHTML(fmt.Sprintf(`{"current_page":%d,"total_pages":2,"duration_label":"month",
			"home_groups":[{"key":"main","homes":[%s]}]}`, calls, homes))
	})
	opts := HotelSearchOptions{CheckIn: "2027-03-01", CheckOut: "2027-05-01", Guests: 2, StayTerm: StayAuto,
		MaxPages: 2, Sort: "nightly_price", SortOrder: "desc"}
	rows, err := SearchLanding(context.Background(), "Austin", opts)
	if err != nil || calls != 2 || len(rows) != 2 || rows[0].Price != 3400 || rows[1].Price != 3100 {
		t.Fatalf("rows=%v calls=%d err=%v", rows, calls, err)
	}
}

func TestLandingCatalogRejectsBrokenOrMismatchedQuotes(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		data   string
		empty  bool
	}{
		{"blocked", 403, `{}`, false},
		{"missing groups", 200, `{}`, false},
		{"missing homes", 200, `{"home_groups":[{"key":"main"}]}`, false},
		{"empty catalog", 200, `{"home_groups":[]}`, true},
		{"changed dates", 200, `{"home_groups":[{"key":"main","homes":[` + strings.Replace(landingMarchHome, "04-01", "04-02", 1) + `]}]}`, false},
		{"wrong label", 200, `{"home_groups":[{"key":"main","homes":[` + strings.Replace(landingMarchHome, "31 nights", "22 nights", 1) + `]}]}`, false},
		{"no total", 200, `{"home_groups":[{"key":"main","homes":[` + strings.NewReplacer("2212", "0", "2290", "0").Replace(landingMarchHome) + `]}]}`, false},
		{"wrong currency", 200, `{"home_groups":[{"key":"main","homes":[` + strings.Replace(landingMarchHome, `"monthly":`, `"currency":"EUR","monthly":`, 1) + `]}]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			landingCatalogStub(t, func(*http.Request) (int, string) { calls++; return tc.status, landingCatalogHTML(tc.data) })
			rows, err := SearchLanding(context.Background(), "Austin", HotelSearchOptions{CheckIn: "2027-03-01", CheckOut: "2027-04-01"})
			if calls != 1 || len(rows) != 0 || (err == nil) != tc.empty {
				t.Fatalf("calls=%d rows=%v err=%v", calls, rows, err)
			}
		})
	}
}

func TestLandingDetailsRequireMatchingUnit(t *testing.T) {
	const page = `<meta property="og:image" content="https://files.example/unit.jpg">
	<script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"homeSlug":"studio","dehydratedState":{"queries":[
		{"state":{"data":{"slug":"other","id":8,"name":"Other","images":[{"url":"https://files.example/other.jpg"}]}}},
		{"state":{"data":{"slug":"studio","id":7,"name":"Studio","bedrooms":0,"baths":"1.0","square_footage":450,
		"property_allows_cats":false,"property_amenities":[{"name":"Gym "},{"name":"Gym"}],"cleaning_fee":"125.0",
		"monthly_cat_rate":35,"monthly_rent":1000,
		"images":[{"dynamic_image_url":"https://files.example/unit.jpg"}],
		"property_images":[{"dynamic_image_url":"https://files.example/pool.jpg"}]}}}
	]}}}}</script>`
	ref := models.SourceRef{Source: "landing", ID: "landing-7", URL: landingBookingURL("studio")}
	m, err := parseRentalPage(ref, []byte(page))
	if err != nil || m["name"] != "Studio" || m["bedrooms"] != float64(0) || m["property_allows_cats"] != false ||
		m["stay_price_verified"] != false || m["availability_checked"] != false || m["monthly_rent"] != nil ||
		!reflect.DeepEqual(m["listed_charges_usd"], map[string]float64{"cleaning_fee": 125, "monthly_cat_rate": 35}) ||
		!reflect.DeepEqual(m["property_amenities"], []string{"Gym"}) ||
		!reflect.DeepEqual(m["photos"], []string{"https://files.example/unit.jpg", "https://files.example/pool.jpg"}) {
		t.Fatalf("facts=%v err=%v", m, err)
	}
	for _, bad := range []models.SourceRef{
		{Source: "landing", ID: "landing-8", URL: ref.URL},
		{Source: "landing", ID: ref.ID, URL: landingBookingURL("other")},
	} {
		if _, err := parseRentalPage(bad, []byte(page)); err == nil {
			t.Fatal("accepted conflicting Landing identity")
		}
	}
}

func TestLandingExplicitStateLimitsMetro(t *testing.T) {
	landingCatalogStub(t, func(req *http.Request) (int, string) {
		body := landingCatalogHTML(`{"duration_label":"month","home_groups":[{"key":"main","homes":[
		{"id":1,"slug":"one","address":"Stella, New Rochelle, NY 10801","price":3400},
		{"id":2,"slug":"two","address":"Parkway, Carteret, NJ 07008","price":3250},
		{"id":3,"slug":"three","address":"Parsippany, NJ 7054","price":3000},
		{"slug":"missing-id","address":"Stella, New Rochelle, NY 10801","price":3200}
		]}]}`)
		return 200, strings.Replace(body, "austin-tx", "new-york-ny", 1)
	})
	for city, want := range map[string]int{"New York": 3, "New York, NY": 1} {
		rows, err := SearchLanding(context.Background(), city, HotelSearchOptions{})
		if err != nil || len(rows) != want || rows[0].HotelID != "landing-1" {
			t.Fatalf("%s: %v, %v", city, rows, err)
		}
	}
}
