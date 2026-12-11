package hotels

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestLandingDatedCatalogUsesOneRequestForMonth(t *testing.T) {
	calls := landingPublicStub(t, landingPublicAustin, func(args map[string]any) (*mcp.CallToolResult, error) {
		scope, _ := args["scope"].(map[string]any)
		if scope["display_city"] != "austin-tx" || args["sort_by"] != "price_asc" || args["start_date"] != "2027-03-01" || args["end_date"] != "2027-04-01" {
			t.Errorf("wrong source search arguments: %#v", args)
		}
		return landingPublicFixture(1, 70, landingPublicMarch), nil
	})
	opts := HotelSearchOptions{CheckIn: "2027-03-01", CheckOut: "2027-03-23", Guests: 2, StayTerm: StayAuto,
		Sort: "total_price", pageCoverage: &hotelPageCoverage{}}
	rows, err := SearchLanding(context.Background(), "Austin", opts)
	if err != nil || len(rows) != 1 || calls.search.Load() != 1 || opts.pageCoverage.reason != "page_limit" {
		t.Fatalf("rows=%d calls=%d limited=%s err=%v", len(rows), calls.search.Load(), opts.pageCoverage.reason, err)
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
	const first = `{"slug":"one","state":"TX","currency":"USD","is_price_monthly":true,"display_price_with_discount":3100,
  "home_url":"https://www.hellolanding.com/homes/one?startDate=2027-03-01&endDate=2027-05-01"}`
	calls := landingPublicStub(t, landingPublicAustin, func(args map[string]any) (*mcp.CallToolResult, error) {
		if args["sort_by"] != "price_desc" || args["end_date"] != "2027-05-01" {
			t.Errorf("lost source context: %#v", args)
		}
		page := int(args["page"].(float64))
		rows := first
		if page == 2 {
			rows += "," + strings.NewReplacer("one", "two", "3100", "3400").Replace(first)
		}
		return landingPublicFixture(page, 2, rows), nil
	})
	opts := HotelSearchOptions{CheckIn: "2027-03-01", CheckOut: "2027-05-01", Guests: 2, StayTerm: StayAuto,
		MaxPages: 2, Sort: "nightly_price", SortOrder: "desc"}
	rows, err := SearchLanding(context.Background(), "Austin", opts)
	if err != nil || calls.search.Load() != 2 || calls.initialize.Load() > 1 || calls.list.Load() != 1 || calls.markets.Load() != 1 ||
		len(rows) != 2 || rows[0].Price != 3400 || rows[1].Price != 3100 {
		t.Fatalf("rows=%v calls=%d sessions=%d tool lists=%d err=%v", rows, calls.search.Load(), calls.initialize.Load(), calls.list.Load(), err)
	}
}

func TestLandingCatalogRejectsBrokenOrMismatchedQuotes(t *testing.T) {
	for _, tc := range []struct {
		name, home     string
		isError, empty bool
	}{
		{"tool error", "", true, false},
		{"empty catalogue", "", false, true},
		{"changed dates", strings.Replace(landingPublicMarch, "04-01", "04-02", 1), false, false},
		{"wrong label", strings.Replace(landingPublicMarch, "31 nights", "22 nights", 1), false, false},
		{"no total", strings.NewReplacer("2212", "0", "2290", "0").Replace(landingPublicMarch), false, false},
		{"wrong currency", strings.Replace(landingPublicMarch, "USD", "EUR", 1), false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := landingPublicStub(t, landingPublicAustin, func(map[string]any) (*mcp.CallToolResult, error) {
				result := landingPublicFixture(1, 1, tc.home)
				result.IsError = tc.isError
				return result, nil
			})
			rows, err := SearchLanding(context.Background(), "Austin", HotelSearchOptions{CheckIn: "2027-03-01", CheckOut: "2027-04-01"})
			if calls.search.Load() != 1 || len(rows) != 0 || (err == nil) != tc.empty {
				t.Fatalf("calls=%d rows=%v err=%v", calls.search.Load(), rows, err)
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
	cities := `[{"slug":"new-york-ny","name":"New York","state":"NY"},{"slug":"carteret-nj","name":"Carteret","state":"NJ"}]`
	landingPublicStub(t, cities, func(args map[string]any) (*mcp.CallToolResult, error) {
		scope, _ := args["scope"].(map[string]any)
		if scope["display_city"] != "new-york-ny" {
			t.Errorf("not a city-scoped search: %#v", args)
		}
		result := landingPublicFixture(1, 2, `{"slug":"one","state":"NY","currency":"USD","is_price_monthly":true,"price":3400,
   "home_url":"https://www.hellolanding.com/homes/one"},
   {"slug":"two","state":"NJ","currency":"USD","is_price_monthly":true,"price":3250,
   "home_url":"https://www.hellolanding.com/homes/two"}`)
		result.StructuredContent.(map[string]any)["display_city"] = map[string]any{"slug": "new-york-ny", "name": "New York", "state": "NY"}
		return result, nil
	})
	for _, city := range []string{"New York", "New York, NY"} {
		rows, err := SearchLanding(context.Background(), city, HotelSearchOptions{})
		if err != nil || len(rows) != 1 || rows[0].HotelID != "one" {
			t.Fatalf("%s: %v, %v", city, rows, err)
		}
	}
}
