package travelmcp

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/detailcache"
	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestCombinedSearchOptions(t *testing.T) {
	got, err := combinedSearchOptions("https://www.hotelscombined.com/hotels/example", HotelRequest{Sort: "cheapest", Stars: 4, MinRating: 8, Amenities: []string{"Wi-Fi", "pool"}})
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(got)
	if err != nil || u.Query().Get("sort") != "price_a" || u.Query().Get("fs") != "stars=4,5;extendedrating=great;amenities=wifi,pool" {
		t.Fatalf("unexpected search options: %s (%v)", got, err)
	}
	if _, err := combinedSearchOptions(got, HotelRequest{Sort: "unknown"}); err == nil {
		t.Fatal("unsupported sorting was silently ignored")
	}
}

func TestCombinedStyleAndDeals(t *testing.T) {
	got, err := combinedSearchOptions("https://www.hotelscombined.com/hotels/example", HotelRequest{HotelsCombinedStyles: []string{"budget", "family"}, HotelsCombinedDeals: []string{"member rates"}})
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(got)
	if u.Query().Get("fs") != "ambiance=budget,familyfriendly;deals=memberrates" {
		t.Fatalf("unexpected filter: %s", got)
	}
	if _, err := combinedSearchOptions(got, HotelRequest{HotelsCombinedStyles: []string{"unknown"}}); err == nil {
		t.Fatal("unsupported style was silently ignored")
	}
}

func TestCombinedPropertyTypes(t *testing.T) {
	got, err := combinedSearchOptions("https://www.hotelscombined.com/hotels/example", HotelRequest{HotelsCombinedTypes: []string{"hostel", "villa"}})
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(got)
	if u.Query().Get("fs") != "property-type=hostel,rental:villa" {
		t.Fatalf("unexpected property types: %s", got)
	}
	if _, err := combinedSearchOptions(got, HotelRequest{HotelsCombinedTypes: []string{"unknown"}}); err == nil {
		t.Fatal("unsupported property type was silently ignored")
	}
}

func TestCombinedBookingSites(t *testing.T) {
	for _, tc := range []struct {
		request HotelRequest
		want    string
	}{
		{HotelRequest{HotelsCombinedSites: []string{"Agoda.com"}}, "providers=~Agoda.com"},
		{HotelRequest{HotelsCombinedExcludedSites: []string{"Agoda.com", "Booking.com"}}, "providers=-Agoda.com,Booking.com"},
	} {
		got, err := combinedSearchOptions("https://www.hotelscombined.com/hotels/example", tc.request)
		if err != nil {
			t.Fatal(err)
		}
		u, _ := url.Parse(got)
		if u.Query().Get("fs") != tc.want {
			t.Fatalf("unexpected site filter: %s", got)
		}
	}
	if _, err := combinedSearchOptions("https://www.hotelscombined.com/", HotelRequest{HotelsCombinedSites: []string{"Agoda.com;amenities=pool"}}); err == nil {
		t.Fatal("accepted filter injection")
	}
}

func TestCombinedPageMustActuallyBeSelected(t *testing.T) {
	body := `<button aria-label="Page 1" aria-pressed="true"></button><button aria-label="Page 2" aria-pressed="false"></button>`
	if !combinedHasPage(body, 2, false) || combinedHasPage(body, 2, true) || combinedHasPage(body, 3, false) {
		t.Fatal("pagination availability or active page was misread")
	}
	body = strings.Replace(body, `aria-pressed="false"`, `aria-pressed="true"`, 1)
	if !combinedHasPage(body, 2, true) {
		t.Fatal("selected page 2 was not detected")
	}
}

func TestCombinedSearchFilters(t *testing.T) {
	req := HotelRequest{Sort: "expensive", Currency: "USD", MinPrice: 40, MaxPrice: 300, Stars: 3, MinRating: 8.5, RefundableRequired: true, PropertyType: "hostel", Amenities: []string{"air conditioning", "fitness", "pet friendly"}}
	got, err := combinedSearchOptions("https://www.hotelscombined.com/hotels/example", req)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(got)
	if err != nil || u.Query().Get("sort") != "price_b" || u.Query().Get("fs") != "price=40-300;stars=3,5;extendedrating=great;freebies=freecancellation;amenities=ac,fitness,pets;property-type=hostel" {
		t.Fatalf("unexpected filters %s (%v)", got, err)
	}
	rows := combinedFilterRows([]models.HotelResult{{Name: "A", Price: 100, Rating: 8.4}, {Name: "B", Price: 100, Rating: 8.7}, {Name: "C", Price: 100, Rating: 0}}, req)
	if len(rows) != 1 || rows[0].Name != "B" {
		t.Fatalf("rating filter: %#v", rows)
	}
}

func TestCombinedSearchCardFactsAndOffers(t *testing.T) {
	doc := `<html><span class="currency-code">USD</span><div role="group"><div class="yuAt-description">The Hotel A is a 4 stars property located in the Sathon neighborhood. It has a review score of 8.9 based on 2,853 reviews.</div><div class="resultInner"><a class="big-name">Hotel A</a><a href="/book/hotel?code=abc"><img class="provider-logo" alt="Booking.com"><span>Free cancellation</span><div class="Ptt7-price">$190</div></a><div class="priceSection"><div class="price-provider"><img alt="Agoda"></div><span class="primary-price">$189</span></div></div></div><div>Prices are based on 1 night, including fees but not including taxes</div></html>`
	rows, err := combinedParseHTML(strings.NewReader(doc), "https://www.hotelscombined.com/hotels/example", HotelRequest{Adults: 2, Rooms: 1})
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows=%#v err=%v", rows, err)
	}
	row := rows[0]
	if row.Stars != 4 || row.Rating != 8.9 || row.ReviewCount != 2853 || row.Neighborhood != "Sathon" || len(row.Sources) != 2 || row.Sources[1].Price != 190 || row.Sources[1].Seller != "Booking.com" || row.Sources[1].Refundable == nil || !*row.Sources[1].Refundable {
		t.Fatalf("unexpected card: %#v", row)
	}
}

func TestCombinedRenderedDatedPrices(t *testing.T) {
	req := HotelRequest{CheckIn: "2027-02-10", CheckOut: "2027-02-12", Adults: 2, Rooms: 1, Limit: 1}
	rows := combinedParseRendered([]combinedRendered{{Name: "First Hotel", Price: "$189", Seller: "Booking.com"}, {Name: "Second Hotel", Price: "$200"}}, "https://www.hotelscombined.com/hotels/Test-c1/2027-02-10/2027-02-12/2adults", req)
	if len(rows) != 1 || rows[0].Price != 189 || rows[0].Currency != "USD" || rows[0].Sources[0].CheckIn != req.CheckIn || rows[0].Sources[0].CheckOut != req.CheckOut || rows[0].Sources[0].Seller != "Booking.com" || rows[0].Sources[0].PriceBasis != models.PriceBasisRoomNightly {
		t.Fatalf("unexpected priced results: %#v", rows)
	}
	if got := combinedParseRendered([]combinedRendered{{Name: "No price", Price: "not available"}, {Name: "Wrong currency", Price: "€99"}}, "https://www.hotelscombined.com/", req); len(got) != 0 {
		t.Fatalf("accepted unverifiable price: %#v", got)
	}
}

func TestCombinedHTMLUsesRenderedPrices(t *testing.T) {
	doc := `<html><span class="x-currency-code">USD</span><div class="x-resultInner"><a class="x-big-name">Hotel A</a><div class="x-priceSection"><div class="x-price-provider"><img alt="Booking.com"></div><span class="x-primary-price">$189</span></div></div><div>Prices are based on 1 night, including fees but not including taxes</div></html>`
	req := HotelRequest{CheckIn: "2027-02-10", CheckOut: "2027-02-12", Adults: 2, Rooms: 1}
	rows, err := combinedParseHTML(strings.NewReader(doc), "https://www.hotelscombined.com/hotels/example", req)
	if err != nil || len(rows) != 1 || rows[0].Price != 189 || rows[0].Sources[0].Seller != "Booking.com" {
		t.Fatalf("rows=%#v err=%v", rows, err)
	}
	if _, err = combinedParseHTML(strings.NewReader(strings.Replace(doc, "USD", "EUR", 1)), "https://www.hotelscombined.com/", req); err == nil {
		t.Fatal("accepted unknown currency")
	}
}

func TestCombinedStayTotalAndSuggestedResults(t *testing.T) {
	doc := `<span class="currency-code">USD</span><div class="resultInner"><a class="big-name">Hotel A</a><div class="priceSection"><span class="primary-price">$200</span></div></div><div>Here are some other great options</div><div class="resultInner"><a class="big-name">Unfiltered</a><div class="priceSection"><span class="primary-price">$100</span></div></div><div>Prices are based on the total cost of the stay, including fees but not including taxes</div>`
	rows, err := combinedParseHTML(strings.NewReader(doc), "https://www.hotelscombined.com/hotels/example", HotelRequest{CheckIn: "2027-02-10", CheckOut: "2027-02-12", Adults: 2, Rooms: 1})
	if err != nil || len(rows) != 1 || rows[0].Name != "Hotel A" || rows[0].Price != 200 || rows[0].NightlyPrice != 100 || rows[0].TotalPrice != 200 || rows[0].PriceDerived != "nightly_price" || rows[0].Sources[0].Price != 200 || rows[0].Sources[0].PriceBasis != models.PriceBasisRoomTotal {
		t.Fatalf("unexpected stay prices: %#v (%v)", rows, err)
	}
}

func TestCombinedDetailPhotosAndIdentity(t *testing.T) {
	doc := `<html><section id="overviewSection"><h1>Hotel A</h1><img src="https://content.r9cdn.net/rimg/himg/a.jpg"><img src="/rimg/himg/b.jpg"><img src="https://evil.example/rimg/himg/fake.jpg"></section><section id="amenitiesSection">Free Wi-Fi</section><section id="locationSection">Bangkok</section></html>`
	details, err := combinedParseDetails(strings.NewReader(doc), "123", "Hotel A", "https://www.hotelscombined.com/hotels/a")
	if err != nil {
		t.Fatal(err)
	}
	photos, ok := details["photos"].([]string)
	if !ok || len(photos) != 2 || !strings.Contains(photos[0], "r9cdn.net") || photos[1] != "https://www.hotelscombined.com/rimg/himg/b.jpg" || details["amenities"] != "Free Wi-Fi" {
		t.Fatalf("unexpected details: %#v", details)
	}
	if _, err := combinedParseDetails(strings.NewReader(doc), "123", "Hotel B", "https://www.hotelscombined.com/hotels/a"); err == nil {
		t.Fatal("accepted a different hotel")
	}
}

func TestCombinedDetailEmbeddedPhotos(t *testing.T) {
	doc := `<script id="jsonData_R9DataStorage" type="application/json">{"serverData":{"HotelDetailsData":{"hotel":{"amenities":{"categories":[{"localizedName":"Entertainment","amenities":[{"code":"tv","localizedName":"TV"}]}]},"photos":[{"imageSrc":"\u002Frimg\u002Fhimg\u002Fabc.jpg"},{"imageSrc":"https://evil.example/rimg/himg/bad.jpg"},{"imageSrc":"\u002Frimg\u002Fhimg\u002Fabc.jpg"}]}}}}</script><section id="overviewSection"><h1>Hotel A</h1></section>`
	details, err := combinedParseDetails(strings.NewReader(doc), "123", "Hotel A", "https://www.hotelscombined.com/hotels/a")
	if err != nil {
		t.Fatal(err)
	}
	categories := details["amenity_categories"].([]combinedAmenityCategory)
	if len(categories) != 1 || len(categories[0].Amenities) != 1 || categories[0].Amenities[0].Name != "TV" {
		t.Fatalf("unexpected amenity categories: %#v", categories)
	}
	photos := details["photos"].([]string)
	if len(photos) != 1 || photos[0] != "https://www.hotelscombined.com/rimg/himg/abc.jpg" {
		t.Fatalf("unexpected embedded photos: %#v", photos)
	}
}

func TestCombinedDetailReference(t *testing.T) {
	path := "/hotels/Hotel-A,Bangkok-p18056-h123-details/2027-02-10/2027-02-12/2adults?psid=example&viewRank=0"
	got := combinedDetailReference(path)
	if got != "https://www.hotelscombined.com"+path {
		t.Fatalf("search session was not preserved: %q", got)
	}
	for _, invalid := range []string{"https://evil.example" + path, "//evil.example" + path, "/hotels/not-a-property", "https://www.hotelscombined.com" + path + "#fragment"} {
		if combinedDetailReference(invalid) != "" {
			t.Fatalf("accepted invalid reference %q", invalid)
		}
	}
}

func TestCombinedSearchPreservesDetailReference(t *testing.T) {
	doc := `<span class="currency-code">USD</span><div class="resultInner"><a class="big-name" href="/hotels/Hotel-A,Bangkok-p18056-h123-details/2027-02-10/2027-02-12/2adults?psid=test&amp;viewRank=0">Hotel A</a><div class="priceSection"><span class="primary-price">$200</span></div></div><div>Prices are based on 1 night, including fees but not including taxes</div>`
	rows, err := combinedParseHTML(strings.NewReader(doc), "https://www.hotelscombined.com/hotels/example", HotelRequest{Adults: 2, Rooms: 1})
	if err != nil || len(rows) != 1 || len(rows[0].SourceRefs) != 1 || !strings.Contains(rows[0].SourceRefs[0].URL, "psid=test") {
		t.Fatalf("search result lost its detail reference: %#v (%v)", rows, err)
	}
}

func TestCombinedDetailOffers(t *testing.T) {
	doc := `<section id="overviewSection"><h1>Hotel A</h1></section><section id="ratesSection"><div role="group" aria-label="Booking.com"><div role="button"><div class="c5NJT-row-description">Superior room</div><div class="BZag-freebie">free cancellation</div><div class="BZag-freebie">Pay later</div><a href="/book/hotel?code=abc">$160</a><span class="vXg0-price-type">Before taxes</span></div></div></section>`
	details, err := combinedParseDetails(strings.NewReader(doc), "123", "Hotel A", "https://www.hotelscombined.com/hotels/a")
	if err != nil {
		t.Fatal(err)
	}
	offers := details["offers"].([]map[string]string)
	if len(offers) != 1 || offers[0]["seller"] != "Booking.com" || offers[0]["price"] != "$160" || offers[0]["room"] != "Superior room" || offers[0]["conditions"] != "free cancellation; Pay later" || offers[0]["price_type"] != "Before taxes" || details["offers_status"] != "observed" {
		t.Fatalf("unexpected offers: %#v", offers)
	}
}

func TestCombinedPropertySearchReference(t *testing.T) {
	const path = "/hotels/Eastin-Grand-Hotel-Sathorn,Bangkok-p18056-h629844/2027-02-10/2027-02-12/2adults"
	detail := "https://www.hotelscombined.com/hotels/Eastin-Grand-Hotel-Sathorn,Bangkok-p18056-h629844-details/2027-02-10/2027-02-12/2adults?psid=example"
	got := combinedPropertySearchReference(detail)
	if got != "https://www.hotelscombined.com"+path {
		t.Fatalf("unexpected search reference %q", got)
	}
	if combinedPropertySearchReference("https://evil.example"+path) != "" {
		t.Fatal("accepted a different host")
	}
}

func TestCombinedSearchOffersMatchPropertyID(t *testing.T) {
	rows := []models.HotelResult{
		{SourceRefs: []models.SourceRef{{URL: "https://www.hotelscombined.com/hotels/Other-p1-h123-details/2027-02-10/2027-02-12/2adults"}}, Sources: []models.PriceSource{{Seller: "Wrong", Price: 1}}},
		{SourceRefs: []models.SourceRef{{URL: "https://www.hotelscombined.com/hotels/Right-p1-h629844-details/2027-02-10/2027-02-12/2adults"}}, Sources: []models.PriceSource{{Seller: "Correct", Price: 129}}},
	}
	offers := combinedSearchOffersForID(rows, "629844", "Right")
	if len(offers) != 1 || offers[0].Seller != "Correct" || offers[0].Price != 129 || combinedSearchOffersForID(rows, "999", "Wrong") != nil {
		t.Fatalf("incorrect identity matching: %#v", offers)
	}
	pinned := []models.HotelResult{{Name: "Right", Sources: []models.PriceSource{{Price: 129}}}}
	if got := combinedSearchOffersForID(pinned, "629844", "Right"); len(got) != 1 || got[0].Price != 129 {
		t.Fatalf("pinned property without a details link: %#v", got)
	}
	pinned = append(pinned, pinned[0])
	if combinedSearchOffersForID(pinned, "629844", "Right") != nil {
		t.Fatal("accepted ambiguous matching names")
	}
}

func TestCombinedOfferCacheExpiresAndSeparatesStays(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TRVL_DETAIL_CACHE_DIR", dir)
	key := combinedOfferKey{ID: "629844", CheckIn: "2027-02-10", CheckOut: "2027-02-12", Adults: 2}
	combinedPutOffers(key, []models.PriceSource{{Seller: "Booking.com", Price: 160, Warnings: []string{"original"}}})
	path := filepath.Join(dir, combinedDetailCacheKey(key))
	old := time.Now().Add(-9 * time.Minute)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	first := combinedGetOffers(key)
	if len(first) != 1 || first[0].Price != 160 {
		t.Fatalf("missing fresh offer: %#v", first)
	}
	info, err := os.Stat(path)
	if err != nil || !info.ModTime().After(old) {
		t.Fatalf("successful read did not extend idle deadline: %v", err)
	}
	first[0].Warnings[0] = "changed"
	if combinedGetOffers(key)[0].Warnings[0] != "original" {
		t.Fatal("cached offer shares mutable data with caller")
	}
	other := key
	other.CheckOut = "2027-02-13"
	if combinedGetOffers(other) != nil {
		t.Fatal("returned an offer for a different stay")
	}
	other = key
	other.Adults++
	if combinedGetOffers(other) != nil {
		t.Fatal("returned an offer for a different party")
	}
	expired := time.Now().Add(-10 * time.Minute)
	if err := os.Chtimes(path, expired, expired); err != nil {
		t.Fatal(err)
	}
	if combinedGetOffers(key) != nil {
		t.Fatal("returned an offer after ten idle minutes")
	}
}

func TestCombinedOfferSharedCache(t *testing.T) {
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	req := HotelRequest{CheckIn: "2027-02-10", CheckOut: "2027-02-12", Adults: 2}
	row := models.HotelResult{
		SourceRefs: []models.SourceRef{{URL: "https://www.hotelscombined.com/hotels/Grand-p1-h321-details/2027-02-10/2027-02-12/2adults"}},
		Sources:    []models.PriceSource{{Seller: "Booking.com", Price: 160}},
	}
	combinedCacheSearchRows([]models.HotelResult{row}, req)
	key := combinedOfferKey{ID: "321", CheckIn: req.CheckIn, CheckOut: req.CheckOut, Adults: req.Adults}
	var offers []models.PriceSource
	if !detailcache.Get(combinedDetailCacheKey(key), &offers) || len(offers) != 1 || offers[0].Price != 160 {
		t.Fatalf("shared cache did not receive matching offers: %+v", offers)
	}
	// No stale fallback in process memory when another worker replaces a quote.
	offers[0].Price = 179
	if !detailcache.Put(combinedDetailCacheKey(key), offers) {
		t.Fatal("failed to update shared offer")
	}
	if got := combinedGetOffers(key); len(got) != 1 || got[0].Price != 179 {
		t.Fatalf("stale offer: %+v", got)
	}
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	if combinedGetOffers(key) != nil {
		t.Fatal("offer leaked across cache directories")
	}
}

func TestGenericAmenityFiltersOnlyUseSupportedFilters(t *testing.T) {
	got := openBNBAmenityFilters([]string{"free_wifi", "washing machine", "balcony"})
	if !reflect.DeepEqual(got, []string{"wifi", "washer"}) {
		t.Fatalf("Airbnb filters: %v", got)
	}
	result, err := combinedSearchOptions("https://www.hotelscombined.com/hotels/example", HotelRequest{Amenities: []string{"free_wifi", "washing machine", "balcony"}})
	if err != nil || !strings.Contains(result, "wifi") {
		t.Fatalf("HotelsCombined result %q, error %v", result, err)
	}
}

func TestCombinedRenderUsesGottemDefaultOrder(t *testing.T) {
	cfg := combinedRenderConfig("/routes.toml", "")
	if len(cfg.Routes) != 0 || cfg.MaxAttempts != 0 {
		t.Fatalf("default fallback config: %#v", cfg)
	}
	page := combinedRenderConfig("/routes.toml", " page2.a, page2.b ")
	if !reflect.DeepEqual(page.Routes, []string{"page2.a", "page2.b"}) || page.MaxAttempts != 2 {
		t.Fatalf("pagination config: %#v", page)
	}
}

func TestCombinedPaginationRejectsEmptyRoutes(t *testing.T) {
	t.Setenv("TRVL_HOTEL_RENDER_CONFIG", "/routes.toml")
	t.Setenv("TRVL_HOTEL_PAGINATION_ROUTES", " , ")
	if result := combinedFetchPage(context.Background(), "https://www.hotelscombined.com/", 2, HotelRequest{}); result.err == nil {
		t.Fatal("empty pagination routes must not fall back to the first page")
	}
}

func TestCombinedNightlyBudgetForWholeParty(t *testing.T) {
	rows := []models.HotelResult{
		{Name: "one room", NightlyPrice: 72, PriceScope: "per_room"},
		{Name: "both rooms", NightlyPrice: 144, PriceScope: "entire_party"},
	}
	req := HotelRequest{Currency: "USD", Rooms: 2, MinPrice: 100, MaxPrice: 150}
	if got := combinedFilterRows(rows, req); len(got) != 2 || got[0].NightlyPrice != 72 {
		t.Fatalf("per-room amount must be multiplied only for comparison: %+v", got)
	}
	req.MinPrice, req.MaxPrice = 0, 100
	if got := combinedFilterRows(rows, req); len(got) != 0 {
		t.Fatalf("per-room budget leaked %+v", got)
	}
}

func TestCombinedPageLimit(t *testing.T) {
	for requested, want := range map[int]int{0: 3, 1: 1, 4: 4, 5: 5, 6: 5} {
		if got := combinedPageLimit(requested); got != want {
			t.Errorf("limit(%d) = %d, want %d", requested, got, want)
		}
	}
}

func TestCombinedPageFallback(t *testing.T) {
	for page := 1; page <= 5; page++ {
		var tried []string
		routes := []string{"failed", "wrong", "selected", "unused"}
		result := combinedSelectPage(context.Background(), page, routes, func(route string) combinedPage {
			tried = append(tried, route)
			if route == "failed" {
				return combinedPage{err: os.ErrDeadlineExceeded}
			}
			selected := page
			if route == "wrong" {
				selected = 1
			}
			return combinedPage{body: fmt.Sprintf(`<button aria-label="Page %d" aria-pressed="true"></button>`, selected)}
		})
		want := 3
		if page == 1 {
			want = 2
		}
		if result.err != nil || !reflect.DeepEqual(tried, routes[:want]) || !combinedHasPage(result.body, page, true) {
			t.Fatalf("page %d tried %v: %v", page, tried, result.err)
		}
	}
}

func TestCombinedPagesFollowEachSelectedPage(t *testing.T) {
	for _, fail := range []int{0, 3} {
		var tried []int
		rows, err := combinedCollectPages(HotelRequest{MaxPages: 5}, func(page int) combinedPage {
			tried = append(tried, page)
			if page == fail {
				return combinedPage{err: os.ErrDeadlineExceeded}
			}
			return combinedPage{body: fmt.Sprintf(`<button aria-label="Page %d"></button>`, page+1), rows: []models.HotelResult{{Name: fmt.Sprint(page)}}}
		})
		if fail == 0 && (len(rows) != 5 || !reflect.DeepEqual(tried, []int{1, 2, 3, 4, 5}) || err == nil || !strings.Contains(err.Error(), "first 5 pages")) {
			t.Fatalf("rows=%d tried=%v err=%v", len(rows), tried, err)
		}
		if fail == 3 && (len(rows) != 2 || !reflect.DeepEqual(tried, []int{1, 2, 3}) || err == nil || !strings.Contains(err.Error(), "page 3")) {
			t.Fatalf("rows=%d tried=%v err=%v", len(rows), tried, err)
		}
	}
}
