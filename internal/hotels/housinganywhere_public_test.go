package hotels

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
	"golang.org/x/time/rate"
)

const haFlatExample = `{"recordType":"unit-type","unitTypeInternalID":100,"id":999,
 "listingPath":"/room/ut100/de/Berlin/test-street","street":"Test Street",
 "city":"Berlin","country":"Germany","propertyType":"PRIVATE_ROOM",
 "facility_total_size":"64","facility_bedroom_size":"13","freePlaces":2,
 "minimalRentalPeriod":1,"bookableDateFromStart":"2027-03-01T00:00:00Z",
 "price":117740,"currency":"USD","priceEUR":1090,"priceType":"flat",
 "pricingValues":{"flat":1177,"monthly":{"m-03":1393}}}`

const haSeasonalExample = `{"recordType":"unit-type","unitTypeInternalID":200,
 "listingPath":"/room/ut200/de/Berlin/other-street","freePlaces":3,
 "city":"Berlin","country":"Germany","propertyType":"APARTMENT",
 "price":108,"currency":"USD","priceEUR":1,"priceType":"monthly",
 "pricingValues":{"flat":1,"monthly":{"m-02":680,"m-03":1070}}}`

func haPublicResponse(offset int, listings ...string) string {
	raw := fmt.Sprintf(`{"loaderData":{"0":null,"0-23":{
 "cityInfo":{"city":"Berlin","country":"Germany"},
 "filters":{"startDate":"2027-03-01","endDate":"2027-04-01","flexDays":0,"sorting":"lowToHigh"},
 "pageInfo":{"offset":%d,"pages":3,"total":12},
 "listings":[%s]}}}`, offset, strings.Join(listings, ","))
	data, _ := json.Marshal(raw)
	return `<script>window.__staticRouterHydrationData = JSON.parse(` + string(data) + `);</script>`
}

func haPublicStub(t *testing.T, serve func(*http.Request) string) {
	t.Helper()
	enabled, client, limiter := housinganywhereEnabled, haHTTPClient, haLimiter
	t.Cleanup(func() { housinganywhereEnabled, haHTTPClient, haLimiter = enabled, client, limiter })
	housinganywhereEnabled = true
	haLimiter = rate.NewLimiter(rate.Inf, 1)
	haHTTPClient = &http.Client{Transport: destinationScopeRoundTripper(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.URL.Host != "housinganywhere.com" || r.URL.Path != "/s/Berlin--Germany" {
			t.Fatalf("unexpected public search %s %s", r.Method, r.URL)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(serve(r)))}, nil
	})}
}

func TestHousingAnywhereDatedPublicSearch(t *testing.T) {
	calls := 0
	haPublicStub(t, func(r *http.Request) string {
		calls++
		q := r.URL.Query()
		if q.Get("currency") != "USD" || q.Get("startDate") != "2027-03-01" || q.Get("endDate") != "2027-04-01" ||
			q.Get("flexDays") != "0" || q.Get("sorting") != "lowToHigh" || q.Has("priceMin") || q.Has("priceMax") {
			t.Fatalf("incorrect search filters: %v", q)
		}
		if calls == 1 && !q.Has("page") {
			return haPublicResponse(0, haFlatExample)
		}
		if calls == 2 && q.Get("page") == "2" {
			return haPublicResponse(1, haFlatExample, haSeasonalExample)
		}
		t.Fatalf("unexpected page request %v", q)
		return ""
	})
	// A 22-night comparison uses the full proposed rental month.
	opts := HotelSearchOptions{CheckIn: "2027-03-01", CheckOut: "2027-03-23", StayTerm: StayAuto, Guests: 2, Sort: "price", MaxPages: 2, MinPrice: 10, MaxPrice: 55, pageCoverage: &hotelPageCoverage{}}
	got, err := SearchHousingAnywhere(context.Background(), "Berlin", opts)
	if err != nil || calls != 2 || len(got) != 2 || opts.pageCoverage.reason != "page_limit" {
		t.Fatalf("calls=%d, got=%+v, coverage=%q, err=%v", calls, got, opts.pageCoverage.reason, err)
	}
	if got[0].HotelID != "ut200" || got[0].Price != 1070 || !hasWarning(got[0], models.PriceWarningFirstMonthRent) ||
		got[1].HotelID != "ut100" || got[1].Price != 1177 || got[1].MinStayMonths != 1 || got[1].Name != "13 m² private room in Berlin" {
		t.Fatalf("bad rent or unit identity: %+v", got)
	}
	for _, h := range got {
		if h.Currency != "USD" || h.PriceBasis != models.PriceBasisMonthly || h.TotalPrice != 0 || h.NightlyPrice != 0 || len(h.Sources) != 1 ||
			h.Sources[0].Price != h.Price || h.Sources[0].Currency != "USD" || h.Sources[0].PriceBasis != models.PriceBasisMonthly ||
			HousingAnywhereListingID(h.Sources[0].BookingURL) != h.HotelID {
			t.Fatalf("bad monthly source: %+v", h)
		}
	}
}

func TestHousingAnywhereDatedFiltersAndPaging(t *testing.T) {
	opts := HotelSearchOptions{CheckIn: "2027-03-01", CheckOut: "2027-04-01", Guests: 2, Sort: "cheapest", MaxPages: 3, pageCoverage: &hotelPageCoverage{}}
	for _, tc := range []struct{ name, from, to string }{
		{"outside city", "Berlin", "Schönefeld"},
		{"other country", "Germany", "United States"},
		{"insufficient capacity", `"freePlaces":2`, `"freePlaces":1`},
		{"starts too late", "2027-03-01T", "2027-03-02T"},
		{"property aggregate", "unit-type", "property"},
		{"different unit ID", "ut100", "ut101"},
		{"no monthly rate", `"flat":1177`, `"flat":0`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			haPublicStub(t, func(r *http.Request) string {
				calls++
				switch calls {
				case 1:
					return haPublicResponse(0, strings.ReplaceAll(haFlatExample, tc.from, tc.to))
				case 2:
					return haPublicResponse(1, haSeasonalExample)
				default:
					return haPublicResponse(2, haSeasonalExample)
				}
			})
			opts.pageCoverage.reason = ""
			got, err := SearchHousingAnywhere(context.Background(), "Berlin, DE", opts)
			if err != nil || len(got) != 1 || got[0].HotelID != "ut200" || calls != 3 || opts.pageCoverage.reason != "repeated_page" {
				t.Fatalf("got=%+v calls=%d reason=%q err=%v", got, calls, opts.pageCoverage.reason, err)
			}
		})
	}
}

func TestHousingAnywhereDatedRejectsWrongScope(t *testing.T) {
	opts := HotelSearchOptions{CheckIn: "2027-03-01", CheckOut: "2027-04-01", Sort: "price"}
	for _, body := range []string{
		"<html></html>",
		strings.Replace(haPublicResponse(0, haFlatExample), "2027-04-01", "2027-05-01", 1),
		strings.Replace(haPublicResponse(0, haFlatExample), "lowToHigh", "bestMatch", 1),
		strings.Replace(haPublicResponse(0, haFlatExample), "flexDays", "unknown", 1),
	} {
		t.Run("ignored filters", func(t *testing.T) {
			haPublicStub(t, func(*http.Request) string { return body })
			if got, err := SearchHousingAnywhere(context.Background(), "Berlin, Germany", opts); err == nil || len(got) > 0 {
				t.Fatalf("accepted unrelated results: %+v", got)
			}
		})
	}
	if haDatedSort("expensive") != "highToLow" || haDatedSort("newest") != "mostRecent" {
		t.Fatal("wrong provider sort")
	}
}

func TestHousingAnywhereDatedRateCurrency(t *testing.T) {
	opts := HotelSearchOptions{CheckIn: "2027-03-01", CheckOut: "2027-04-01", Sort: "price", pageCoverage: &hotelPageCoverage{}}
	haPublicStub(t, func(*http.Request) string {
		body := haPublicResponse(0, strings.Replace(haFlatExample, "USD", "EUR", 1), strings.Replace(haSeasonalExample, "USD", "", 1))
		return strings.Replace(body, `total\":12`, `total\":2`, 1)
	})
	got, err := SearchHousingAnywhere(context.Background(), "Berlin, Germany", opts)
	if err != nil || len(got) != 1 || got[0].Currency != "EUR" || got[0].Sources[0].Currency != "EUR" || opts.pageCoverage.reason != "unpriced_or_unmatched_dates" {
		t.Fatalf("got=%+v err=%v coverage=%q", got, err, opts.pageCoverage.reason)
	}
}

func TestHousingAnywhereListingID(t *testing.T) {
	const base = "https://housinganywhere.com/room/ut123/de/Schönefeld/test-street"
	if HousingAnywhereListingID(base) != "ut123" || HousingAnywhereListingID(strings.Replace(base, "ö", "%C3%B6", 1)) != "ut123" {
		t.Fatal("valid public listing rejected")
	}
	for _, bad := range []string{base + "?currency=USD", base + "#test", base + "/../x", base + "%2f", base + "/extra",
		strings.Replace(base, "ö", "%25C3%25B6", 1), strings.Replace(base, "ö", "%2F", 1),
		strings.Replace(base, "ö", "%C3", 1), strings.Replace(base, "ö", "%61", 1),
		strings.Replace(base, "https://", "https://other@", 1), strings.Replace(base, ".com/", ".com.example/", 1),
		strings.Replace(base, "https://", "http://", 1), strings.Replace(base, "Schönefeld", "..", 1)} {
		if id := HousingAnywhereListingID(bad); id != "" {
			t.Errorf("unexpected id %s for %s", id, bad)
		}
	}
}
