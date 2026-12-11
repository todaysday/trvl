package hotels

import (
	"errors"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestRentalListingKeys(t *testing.T) {
	for _, ref := range []models.SourceRef{
		{Source: "anyplace", ID: "ap-1001", URL: anyplaceListingURL("sunny-studio-chiado-lisbon")},
		{Source: "anyplace", ID: "11717", URL: "https://www.anyplace.com/listings/san-francisco/mission-bay-1-br-w-office-11717"},
		{Source: "uniplaces", ID: "157172", URL: uniplacesListingURL("lisbon", "157172")},
		{Source: "wunderflats", ID: "5f7cd8abd18aef00060f1644", URL: wunderflatsListingURL("5f7cd8abd18aef00060f1644")},
		{Source: "housinganywhere", ID: "1048576", URL: haListingURL("/en/rental-unit/apartment-for-rent-berlin/1048576")},
		{Source: "housinganywhere", ID: "ut1110548", URL: "https://housinganywhere.com/room/ut1110548/de/Berlin/rognitzstra-e"},
		{Source: "landing", ID: "landing-1416687", URL: landingBookingURL("apartment-in-salado-tx-waters-edge-2308")},
		{Source: "spotahome", ID: "1763151", URL: spotahomeListingURL("lisbon", "1763151")},
		{Source: "flatio", ID: "94651", URL: "https://www.flatio.com/rent/apartment/94651-lisbon"},
		{Source: "flatio", ID: "123395", URL: "https://www.flatio.com/rent/apartment/123395-vienna-landstraße"},
		{Source: "flatio", ID: "27191", URL: "https://www.flatio.com/rent/house/27191-lisbon"},
		{Source: "flatio", ID: "103880", URL: "https://www.flatio.com/rent/room/103880-lisbon"},
		{Source: "blueground", ID: "1054988P", URL: "https://www.theblueground.com/p/furnished-apartments/ber-1054988p"},
		{Source: "blueground", ID: "327", URL: bluegroundDetailURL("p/furnished-apartments/ath-327")},
	} {
		if RentalListingKey(ref) == "" {
			t.Errorf("rejected original link %+v", ref)
		}
		for _, bad := range []string{
			strings.Replace(ref.URL, "https:", "http:", 1),
			strings.Replace(ref.URL, "https://", "https://user@", 1),
			strings.Replace(ref.URL, "https://", "https://bad.", 1),
			ref.URL + "?redirect=example.org", ref.URL + "/../other", ref.URL + "%2fextra",
		} {
			changed := ref
			changed.URL = bad
			if RentalListingKey(changed) != "" {
				t.Errorf("accepted %s", bad)
			}
		}
		if !rentalSites[ref.Source].slugOnly {
			ref.ID = "wrong"
			if RentalListingKey(ref) != "" {
				t.Errorf("accepted contradictory id %+v", ref)
			}
		}
	}
}

func TestRentalListingRedirectScope(t *testing.T) {
	ref := models.SourceRef{Source: "wunderflats", URL: wunderflatsListingURL("abc")}
	client := rentalDetailClient(ref)
	original, _ := http.NewRequest(http.MethodGet, ref.URL, nil)
	for _, tc := range []struct {
		link    string
		allowed bool
	}{
		{"https://wunderflats.com/en/furnished-apartment/studio/abc", true},
		{"https://wunderflats.com/en/furnished-apartment/g/small-cozy-and-pretty-flat/YNTlJozj_g", true},
		{"https://wunderflats.com/en/furnished-apartment/studio/other", false},
		{"https://wunderflats.com.example.org/en/furnished-apartment/studio/abc", false},
		{"https://wunderflats.com/en/search", false},
	} {
		next, _ := http.NewRequest(http.MethodGet, tc.link, nil)
		check := client.CheckRedirect
		if (check(next, []*http.Request{original}) == nil) != tc.allowed || check(next, []*http.Request{original, next}) == nil {
			t.Errorf("wrong redirect decision for %s", tc.link)
		}
	}
}

func TestRentalPageCanonicalLinkAndGroupMembership(t *testing.T) {
	ref := models.SourceRef{Source: "uniplaces", URL: uniplacesListingURL("lisbon", "157172")}
	canonical := []byte(`<link rel="canonical" href="https://uniplaces.com/accommodation/lisbon/157172"><meta property="og:title" content="Flat">`)
	if _, err := parseRentalPage(ref, canonical); err != nil {
		t.Fatal(err)
	}
	ref = models.SourceRef{Source: "wunderflats", URL: wunderflatsListingURL("5f7cd8abd18aef00060f1644")}
	page := []byte(`<script id="data-hydrant">{"pageData":{"listing":{"groupId":"YNTlJozj_g","group":[{"_id":"5f7cd8abd18aef00060f1644"}]}}}</script><script type="application/ld+json">{"@type":"Apartment","name":"Cozy flat"}</script>`)
	out, err := parseWunderflatsGroup(ref, page, "YNTlJozj_g")
	if err != nil || out["listing_scope"] != "group" || out["availability_checked"] != false {
		t.Fatalf("group metadata %+v, %v", out, err)
	}
	if _, err := parseWunderflatsGroup(ref, page, "other"); err == nil {
		t.Fatal("accepted a different group")
	}
	ref.URL = wunderflatsListingURL("another")
	if _, err := parseWunderflatsGroup(ref, page, "YNTlJozj_g"); err == nil {
		t.Fatal("accepted a different unit")
	}
}

func TestRentalPageFacts(t *testing.T) {
	ref := models.SourceRef{Source: "anyplace", URL: anyplaceListingURL("central")}
	const page = `<meta property="og:url" content="/listing/central">
	<meta property="og:image" content="/cover.jpg"><meta name="description" content="Sunny &amp; quiet">
	<script type="application/ld+json">{"@graph":[
	{"@type":"Organization","name":"Not the apartment","image":"/logo.jpg"},
	{"@type":"Apartment","url":"/listing/other","image":"/other.jpg"},
	{"@type":["Apartment","Product"],"url":"/listing/central","name":"Flat",
	 "image":["/cover.jpg",{"contentUrl":"https://cdn.example.org/bath.jpg"}],
	 "petsAllowed":false,"amenityFeature":[{"name":"Wifi","value":true}],
	 "offers":{"price":8,"availability":"InStock"}}
	]}</script>`
	out, err := parseRentalPage(ref, []byte(page))
	if err != nil || out["name"] != "Flat" || out["description"] != "Sunny & quiet" || out["petsAllowed"] != false || out["amenityFeature"] == nil ||
		!reflect.DeepEqual(out["photos"], []string{"https://www.anyplace.com/cover.jpg", "https://cdn.example.org/bath.jpg"}) ||
		out["offers"] != nil || out["price"] != nil || out["availability_checked"] != false || out["stay_price_verified"] != false {
		t.Fatalf("property facts %+v, %v", out, err)
	}
	if _, err := parseRentalPage(ref, []byte(strings.Replace(page, "/listing/central", "/listing/other", 1))); err == nil {
		t.Fatal("accepted a different canonical property")
	}
	if _, err := parseRentalPage(ref, []byte(`<meta name="description" content="Property search">`)); !errors.Is(err, ErrNoRentalFacts) {
		t.Fatalf("generic page should not count as property facts, got %v", err)
	}
}

func TestRentalPageBlueground(t *testing.T) {
	data, err := os.ReadFile("testdata/blueground_detail_ath327.html")
	if err != nil {
		t.Fatal(err)
	}
	ref := models.SourceRef{Source: "blueground", ID: "327", URL: bluegroundDetailURL("p/furnished-apartments/ath-327")}
	out, err := parseRentalPage(ref, data)
	if err != nil || out["min_stay_months"] != 2 || out["stay_price_verified"] != false || out["photos"] == nil ||
		!reflect.DeepEqual(out["lowest_monthly_rent"], map[string]any{"amount": float64(1120), "currency": "EUR"}) {
		t.Fatalf("Blueground facts %+v, %v", out, err)
	}
}

func TestRentalPageAnyplaceRates(t *testing.T) {
	ref := models.SourceRef{Source: "anyplace", ID: "11717", URL: "https://www.anyplace.com/listings/san-francisco/mission-bay-1-br-w-office-11717"}
	page := []byte(`<script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"urqlState":{"listing":{"data":"{\"propertyInfo\":{\"id\":\"11717\",\"city\":{\"slug\":\"san-francisco\"},\"slug\":\"mission-bay-1-br-w-office-11717\",\"rooms\":[{\"id\":\"12\",\"basePrice\":{\"currency\":\"USD\",\"baseMonthlyRate\":6728,\"baseNightlyRate\":224.27}}]}}"}}}}}</script>`)
	out, err := parseRentalPage(ref, page)
	want := []map[string]any{{"room_id": "12", "base_nightly_rate": 224.27, "base_monthly_rate": float64(6728), "currency": "USD"}}
	if err != nil || !reflect.DeepEqual(out["base_rates"], want) || out["stay_price_verified"] != false {
		t.Fatalf("Anyplace details %+v, %v", out, err)
	}
	ref.ID = "another"
	if _, err := parseRentalPage(ref, page); err == nil {
		t.Fatal("accepted rates for a different property")
	}
}
