package hotels

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestFlatioDatedSearch(t *testing.T) {
	var count atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		q := r.URL.Query()
		if r.URL.Path != "/s/Lisbon" || q.Get("f[from]") != "2027-03-01" || q.Get("f[to]") != "2027-04-01" ||
			q.Get("f[order]") != "cheapest" || q.Get("f[person]") != "3" {
			t.Errorf("unexpected query %s", r.URL)
		}
		kind, id, amount := "room", 123, 596
		if q.Get("page") == "2" {
			kind, id, amount = "house", 234, 540
		}
		fmt.Fprintf(w, `<link rel="next" href="/s/Lisbon?page=3"/>
		<div data-state="&quot;checkIn&quot;:&quot;2027-03-01&quot;,&quot;checkOut&quot;:&quot;2027-04-01&quot;"></div>
		<script type="application/ld+json">{"@graph":[{"@type":"ItemList","itemListElement":[
			{"item":{"url":"https://www.flatio.com/rent/%s/%d-lisbon",
			"address":{"addressLocality":"Lisbon","addressCountry":"PT"},
			"aggregateRating":{"ratingValue":"4.9","bestRating":5,"ratingCount":10},
			"offers":{"price":486,"priceCurrency":"EUR","availability":"https://schema.org/InStock","availabilityStarts":"2027-03-01",
			"priceSpecification":[{"price":486,"referenceQuantity":{"value":30,"unitCode":"DAY"}},
			{"price":572,"priceType":"https://schema.org/StrikethroughPrice","referenceQuantity":{"value":30,"unitCode":"DAY"}},
			{"@type":"CompoundPriceSpecification","name":"total","price":%d,"priceCurrency":"EUR","eligibleQuantity":{"value":31,"unitCode":"DAY","unitText":"night"}}]}}}
		]}]}</script>`, kind, id, amount)
	}))
	defer srv.Close()
	enabled, base, client := flatioEnabled, flatioBaseURL, flatioClient
	flatioEnabled, flatioBaseURL, flatioClient = true, srv.URL, srv.Client()
	defer func() { flatioEnabled, flatioBaseURL, flatioClient = enabled, base, client }()
	opts := HotelSearchOptions{StayTerm: StayAuto, CheckIn: "2027-03-01", CheckOut: "2027-03-23", Guests: 3, ChildrenAges: []int{8}, Sort: "price", MaxPages: 2, pageCoverage: &hotelPageCoverage{}}
	got, err := SearchFlatio(context.Background(), "Lisbon, Portugal", opts)
	if err != nil || count.Load() != 2 || len(got) != 2 || opts.pageCoverage.reason != "page_limit" {
		t.Fatalf("search returned %d rows in %d calls, reason %q, err %v", len(got), count.Load(), opts.pageCoverage.reason, err)
	}
	if got[0].PropertyType != "house" || got[0].Price != 540 || got[1].PropertyType != "room" || got[1].Price != 596 || got[1].Currency != "EUR" || got[1].PriceBasis != models.PriceBasisMonthly || got[1].Rating != 4.9 || got[1].ReviewCount != 10 || got[1].Address != "Lisbon, PT" {
		t.Fatalf("wrong listing or period: %+v", got)
	}
	annotateMonthlyRows(got, opts)
	if o := got[1].MonthlyOption; o == nil || o.ComparisonTotal != 596 || o.RequestedNights != 22 || o.RentalNights != 31 {
		t.Fatalf("wrong monthly comparison: %+v", o)
	}
	got, err = SearchFlatio(context.Background(), "Lisbon, United States", opts)
	if err != nil || len(got) != 0 {
		t.Fatalf("accepted wrong country: %v %v", got, err)
	}
}

func TestFlatioDatedUnits(t *testing.T) {
	for _, tc := range []struct {
		start, end string
		spec       string
		price      float64
		basis      string
	}{
		{"2027-02-01", "2027-03-01", `{"referenceQuantity":{"value":29,"unitCode":"DAY"}}`, 1071, models.PriceBasisMonthly},
		{"2027-03-01", "2027-03-07", `{"referenceQuantity":{"value":7,"unitCode":"DAY"}}`, 1071, models.PriceBasisRoomTotal},
		{"2027-03-01", "2027-04-01", `{"referenceQuantity":{"value":30,"unitCode":"DAY"}}`, 0, ""},
		{"2027-03-01", "2027-03-07", `{"validFrom":"2027-05-01","referenceQuantity":{"value":7,"unitCode":"DAY"}}`, 0, ""},
		{"2027-03-01", "2027-05-01", `{"@type":"CompoundPriceSpecification","name":"total","price":2100,"eligibleQuantity":{"value":61,"unitCode":"DAY","unitText":"night"}}`, 2100, models.PriceBasisRoomTotal},
		{"2027-03-01", "2027-04-01", `{"@type":"CompoundPriceSpecification","name":"total","price":2100,"eligibleQuantity":{"value":61,"unitCode":"DAY","unitText":"night"}}`, 0, ""},
		{"", "", `{"referenceQuantity":{"value":90,"unitCode":"DAY"}}`, 0, ""},
		{"", "", `{"referenceQuantity":{"value":2,"unitCode":"MON"}}`, 0, ""},
		{"", "", `{"referenceQuantity":{"value":1,"unitCode":"MON"}}`, 1071, models.PriceBasisMonthly},
	} {
		o := flatioLDOffers{Price: "1071", PriceCurrency: "EUR", PriceSpecification: []byte(tc.spec)}
		price, basis := o.quote(HotelSearchOptions{CheckIn: tc.start, CheckOut: tc.end, StayTerm: StayAuto})
		if price != tc.price || basis != tc.basis {
			t.Errorf("%s to %s: got %v %q for %s", tc.start, tc.end, price, basis, tc.spec)
		}
	}
}

func TestFlatioIsolatesBrokenAndOffMarketListings(t *testing.T) {
	raw := []byte(`<script type="application/ld+json">{"@graph":[{"@type":"ItemList","itemListElement":[
	{"item":{"offers":{"price":"unpublished"}}},
	{"item":{"url":"https://www.flatio.com/rent/apartment/13-lisbon","offers":{"price":110,"priceCurrency":"EUR","availability":"https://schema.org/SoldOut"}}},
	{"item":{"url":"https://www.flatio.com/rent/apartment/11-lisbon","offers":{"url":"https://www.flatio.com/rent/apartment/12-lisbon","price":100,"priceCurrency":"EUR"}}},
	{"item":{"url":"https://www.flatio.com/rent/room/14-lisbon","offers":{"price":25,"priceCurrency":"EUR"}}}
	]}]}</script>`)
	opts := HotelSearchOptions{pageCoverage: &hotelPageCoverage{}}
	got, err := parseFlatioHTML(raw, opts, "")
	if err != nil || len(got) != 1 || got[0].HotelID != "14" || opts.pageCoverage.reason == "" {
		t.Fatalf("unexpected rows: %+v %v", got, err)
	}
	opts.CheckIn, opts.CheckOut = "2027-03-01", "2027-03-22"
	if _, err := parseFlatioHTML(raw, opts, ""); err == nil {
		t.Fatal("unknown dates accepted as a stay total")
	}
}

func TestRentalPageFlatio(t *testing.T) {
	ref := models.SourceRef{Source: "flatio", ID: "103880", URL: "https://www.flatio.com/rent/room/103880-lisbon"}
	body := []byte(`<script type="application/ld+json">{"@graph":[{"@type":["Room","Product"],"url":"https://www.flatio.com/rent/room/103880-lisbon","name":"Room","image":["https://cdn.test/a.jpg"],"additionalProperty":[{"propertyID":"internetUpload","value":500}],"review":[{"reviewBody":"Great","datePublished":"2026-12-05","author":{"name":"profile"}}],"offers":{"leaseLength":{"minValue":5,"unitCode":"DAY"},"priceSpecification":{"price":628,"validFrom":"2027-03-01"}}}]}</script>`)
	facts, err := parseRentalPage(ref, body)
	if err != nil || facts["stay_price_verified"] != false || facts["photos"] == nil || facts["lease_length"] == nil || facts["property_features"] == nil || facts["advertised_price_specification"] == nil || facts["reviews"] == nil || strings.Contains(fmt.Sprint(facts["reviews"]), "profile") {
		t.Fatalf("unexpected Flatio facts: %v, %v", facts, err)
	}
}

func TestFlatioAscendingRatingKeepsSourceAndPageLimitHonest(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Query().Has("f[order]") {
			t.Errorf("ascending request used a descending source sort: %v", r.URL)
		}
		_, _ = fmt.Fprint(w, `<link rel="next" href="/s/Lisbon?page=2"/>
		<script type="application/ld+json">{"@graph":[{"@type":"ItemList","itemListElement":[
		 {"item":{"url":"https://www.flatio.com/rent/apartment/21-lisbon","aggregateRating":{"ratingValue":"4.9","bestRating":5,"ratingCount":10},"offers":{"price":30,"priceCurrency":"EUR"}}},
		 {"item":{"url":"https://www.flatio.com/rent/apartment/22-lisbon","aggregateRating":{"ratingValue":"3.2","bestRating":5,"ratingCount":10},"offers":{"price":30,"priceCurrency":"EUR"}}}
		 ]}]}</script>`)
	}))
	t.Cleanup(srv.Close)
	enabled, base, client := flatioEnabled, flatioBaseURL, flatioClient
	flatioEnabled, flatioBaseURL, flatioClient = true, srv.URL, srv.Client()
	t.Cleanup(func() { flatioEnabled, flatioBaseURL, flatioClient = enabled, base, client })
	coverage := &hotelPageCoverage{}
	rows, err := SearchFlatio(context.Background(), "Lisbon", HotelSearchOptions{
		Sort: "rating", SortOrder: "asc", MaxPages: 1, pageCoverage: coverage,
	})
	if err != nil || calls != 1 || len(rows) != 2 || rows[0].HotelID != "22" || coverage.reason != "page_limit" {
		t.Fatalf("rows=%v calls=%d coverage=%q err=%v", rows, calls, coverage.reason, err)
	}
}
