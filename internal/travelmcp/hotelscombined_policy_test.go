package travelmcp

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/detailcache"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

const combinedFixtureLink = "https://www.hotelscombined.com/hotels/Grand,City-p1-h321-details/2027-03-01/2027-03-03/2adults?psid=one"
const combinedFixtureOverview = `<section id="overviewSection"><h1>Grand</h1></section><section id="ratesSection"><div role="group" aria-label="Booking.com"><div role="button"><div class="BZag-freebie">free cancellation</div><a href="/book/hotel?code=b">$120</a></div></div><div role="group" aria-label="Agoda"><div role="button"><a href="/book/hotel?code=a">$90</a></div></div></section>`
const combinedFixtureSearch = `<span class="currency-code">USD</span><div class="resultInner"><a class="big-name" href="` + combinedFixtureLink + `">Grand</a><div class="priceSection"><div class="price-provider"><img alt="Booking.com"></div><span class="primary-price">$130</span>Free cancellation</div></div><div>Prices are based on 1 night, including fees but not including taxes</div>`

func combinedFixtureParams() map[string]any {
	return map[string]any{"id": "321", "namespace": combinedHotelNamespace, "check_in": "2027-03-01", "check_out": "2027-03-03", "adults": 2}
}

func TestCombinedCacheScopesRoundTripOriginalReference(t *testing.T) {
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	type sample struct {
		req           HotelRequest
		seller, price string
		want          float64
	}
	cases := []sample{
		{HotelRequest{HotelsCombinedSites: []string{"Booking.com"}}, "Booking.com", "$120", 120},
		{HotelRequest{HotelsCombinedSites: []string{"Agoda.com"}}, "Agoda", "$95", 95},
		{HotelRequest{HotelsCombinedExcludedSites: []string{"Booking.com"}}, "Agoda", "$92", 92},
		{HotelRequest{RefundableRequired: true}, "Booking.com", "$125", 125},
		{HotelRequest{HotelsCombinedDeals: []string{"member rates"}}, "Booking.com", "$103", 103},
		{HotelRequest{}, "Booking.com", "$152", 152},
	}
	var refs []string
	for _, tc := range cases {
		req := tc.req
		req.CheckIn, req.CheckOut, req.Adults, req.Rooms = "2027-03-01", "2027-03-03", 2, 1
		row := combinedRendered{Name: "Grand", DetailURL: combinedFixtureLink, Seller: tc.seller, Price: tc.price, PriceTerms: "free cancellation"}
		rows := combinedParseRendered([]combinedRendered{row}, "https://www.hotelscombined.com/hotels/Test-c1/2027-03-01/2027-03-03/2adults", req)
		combinedCacheSearchRows(rows, req)
		refs = append(refs, rows[0].SourceRefs[0].URL)
	}
	for i, tc := range cases {
		got, err := combinedReadDetails(context.Background(), "Grand", refs[i], combinedFixtureParams(), func(_ context.Context, target, marker string) (string, error) {
			if marker != "overviewSection" || !strings.Contains(target, "psid=one") {
				t.Fatalf("unexpected fetch: %s %s", marker, target)
			}
			return combinedFixtureOverview, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		d := got.(map[string]any)
		cached, _ := d["search_offers"].([]models.PriceSource)
		if len(cached) != 1 || cached[0].Price != tc.want || cached[0].Seller != tc.seller || d["search_offers_status"] != "cached" || d["price_verified_at"] == nil || d["cache_age_seconds"] == nil {
			t.Fatalf("cross-scope offer for %v: %+v", tc, d)
		}
		if i < 4 {
			offers := d["offers"].([]map[string]string)
			if len(offers) != 1 || offers[0]["seller"] != tc.seller || d["rates"] != nil {
				t.Fatalf("unfiltered room offers for %v: %+v", tc, d)
			}
		}
	}
	a := combinedOfferKey{ID: "321", Filters: "freebies=postpay,freecancellation;providers=~Agoda.com,Booking.com"}
	b := a
	b.Filters = "providers=~Booking.com,Agoda.com;freebies=freecancellation,postpay"
	if combinedDetailCacheKey(a) != combinedDetailCacheKey(b) {
		t.Error("same filter set produced different keys")
	}
	b.Filters = strings.Replace(b.Filters, "~", "-", 1)
	if combinedDetailCacheKey(a) == combinedDetailCacheKey(b) {
		t.Error("seller include and exclude scopes collided")
	}
}

func TestCombinedRefreshAndStaleFallback(t *testing.T) {
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	key := combinedOfferKey{ID: "321", CheckIn: "2027-03-01", CheckOut: "2027-03-03", Adults: 2, Filters: "providers=~Booking.com"}
	ref := combinedScopedReference(combinedFixtureLink, key.Filters)
	put := func(when time.Time) {
		combinedPutOffers(key, []models.PriceSource{{Seller: "Booking.com", Price: 99, RetrievedAt: when}})
	}
	checked := time.Now().Add(-11 * time.Minute).UTC()
	put(checked)
	// The disk record has just been written, but its observation is old.
	lookups := 0
	read := func(args map[string]any, failure string) (map[string]any, error) {
		ctx, err := detailcache.WithPricePolicy(context.Background(), args)
		if err != nil {
			t.Fatal(err)
		}
		data, err := combinedReadDetails(ctx, "Grand", ref, combinedFixtureParams(), func(_ context.Context, target, marker string) (string, error) {
			u, _ := url.Parse(target)
			if u.Query().Get("fs") != key.Filters {
				t.Fatalf("lost scope: %s", target)
			}
			if failure == marker {
				return "", errors.New("offline")
			}
			if marker == "overviewSection" {
				if failure == "wrong_property" {
					return strings.ReplaceAll(combinedFixtureOverview, "Grand", "Other hotel"), nil
				}
				return combinedFixtureOverview, nil
			}
			lookups++
			if u.Query().Has("psid") {
				t.Fatalf("search reused transient details query: %s", target)
			}
			if failure == "no_match" {
				return strings.ReplaceAll(combinedFixtureSearch, "-h321-", "-h456-"), nil
			}
			return combinedFixtureSearch, nil
		})
		out, _ := data.(map[string]any)
		return out, err
	}
	got, err := read(nil, "")
	if err != nil || lookups != 1 || got["search_offers_status"] != "observed" || got["search_offers"].([]models.PriceSource)[0].Price != 130 {
		t.Fatalf("old quote accepted as fresh: %+v %v", got, err)
	}
	got, err = read(nil, "")
	if err != nil || lookups != 1 || got["search_offers_status"] != "cached" {
		t.Fatalf("refresh was not persisted: %+v %v", got, err)
	}
	for i, args := range []map[string]any{{"force_refresh": true}, {"max_price_age": 0}, {"max_price_age": 30}} {
		put(time.Now().Add(-time.Minute))
		got, err = read(args, "")
		if err != nil || lookups != i+2 || got["search_offers_status"] != "observed" {
			t.Fatalf("cache override ignored: %+v %v", got, err)
		}
	}
	put(checked)
	got, err = read(nil, "primary-price")
	if err != nil || got["search_offers"] != nil || got["search_offers_status"] != "search_unavailable" {
		t.Fatalf("unrequested stale fallback: %+v %v", got, err)
	}
	stale := map[string]any{"force_refresh": true, "stale_if_error": true}
	for _, failure := range []string{"overviewSection", "primary-price"} {
		got, err = read(stale, failure)
		if err != nil || got["search_offers_status"] != "stale_if_error" || got["price_verified_at"] != checked.Format(time.RFC3339Nano) || got["cache_age_seconds"].(int64) < 660 || got["search_offers"].([]models.PriceSource)[0].Freshness != models.FreshnessStale {
			t.Fatalf("missing stale labels or changed observation time: %+v %v", got, err)
		}
	}
	if _, err = read(stale, "wrong_property"); err == nil {
		t.Fatal("wrong identity gave stale success")
	}
	got, err = read(stale, "no_match")
	if err != nil || got["search_offers_status"] != "property_not_found" || got["search_offers"] != nil {
		t.Fatalf("unrelated rates from fallback: %+v %v", got, err)
	}
	if len(combinedGetOffers(key)) > 0 {
		t.Fatal("successful refresh with no matching property preserved previous rates")
	}
	put(time.Time{})
	if _, err = read(stale, "overviewSection"); err == nil {
		t.Fatal("unknown observation time gave stale success")
	}
}

func TestCombinedFallbackOrderingBeforeLimit(t *testing.T) {
	rows := []models.HotelResult{{Name: "missing"}, {Name: "normal", ReviewCount: 5}, {Name: "popular", ReviewCount: 900}, {Name: "few", ReviewCount: 1}}
	for _, key := range []string{"newest", "popularity", "review_count", "nights_covered"} {
		for _, dir := range []string{"asc", "desc"} {
			req := HotelRequest{Sort: key, SortOrder: dir, Limit: 1}
			target, err := combinedSearchOptions("https://www.hotelscombined.com/hotels/Test?sort=price_a", req)
			if err != nil || strings.Contains(target, "sort=") || sources.HotelOrderingFor("hotelscombined", key, dir).Scope != sources.OrderingFetchedResults {
				t.Fatalf("unexpected native sort %s/%s: %s %v", key, dir, target, err)
			}
			want := "missing"
			if key == "review_count" {
				want = map[string]string{"asc": "few", "desc": "popular"}[dir]
			}
			if filtered := combinedFilterRows(rows, req); len(filtered) != 1 || filtered[0].Name != want {
				t.Errorf("wrong %s/%s first card: %+v", key, dir, filtered)
			}
		}
	}
}

func TestCombinedCacheRejectsContradictoryEvidence(t *testing.T) {
	for _, falseClaim := range []string{"no free cancellation", "free cancellation is not offered", "Non-refundable. Free cancellation not available."} {
		if combinedFreeCancellation(falseClaim) {
			t.Errorf("wrong cancellation: %s", falseClaim)
		}
	}
	req := HotelRequest{CheckIn: "2027-03-01", CheckOut: "2027-03-03", Adults: 2}
	for _, mismatch := range []string{"2027-03-01", "2027-03-03", "2adults"} {
		row := combinedRendered{Name: "Grand", Price: "$99", DetailURL: strings.Replace(combinedFixtureLink, mismatch, "2027-03-02", 1)}
		if mismatch == "2adults" {
			row.DetailURL = strings.Replace(combinedFixtureLink, mismatch, "3adults", 1)
		}
		if len(combinedParseRendered([]combinedRendered{row}, "", req)) > 0 {
			t.Errorf("accepted contradictory stay: %s", mismatch)
		}
	}
	for _, malformed := range []string{"providers=~", "providers=Booking.com", "providers=~Agoda.com;providers=-Agoda.com", "sort=unexpected"} {
		if _, err := combinedParseOfferFilter(malformed); err == nil {
			t.Errorf("accepted malformed scope %q", malformed)
		}
	}
}

func TestCombinedDiscoveryRespectsRateScopeBeforeRanking(t *testing.T) {
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	req := HotelRequest{CheckIn: "2027-03-01", CheckOut: "2027-03-03", Adults: 2, Rooms: 1, Limit: 1}
	alternate := combinedOffer{Seller: "Booking.com", Price: "$120", Terms: "Free cancellation", URL: "https://www.hotelscombined.com/book/hotel?code=alt"}
	input := []combinedRendered{
		{Name: "Excluded", Price: "$10", Seller: "Agoda"},
		{Name: "Grand", DetailURL: combinedFixtureLink, Price: "$90", Seller: "Agoda", Offers: []combinedOffer{alternate}},
	}
	for _, scope := range []HotelRequest{
		{HotelsCombinedSites: []string{"Booking.com"}}, {HotelsCombinedExcludedSites: []string{"Agoda.com"}}, {RefundableRequired: true},
	} {
		scope.CheckIn, scope.CheckOut, scope.Rooms, scope.Adults = req.CheckIn, req.CheckOut, req.Rooms, req.Adults
		rows := combinedParseRendered(input, "", scope)
		scope.Limit = req.Limit
		got := combinedFilterRows(rows, scope)
		if len(got) != 1 || got[0].Name != "Grand" || len(got[0].Sources) != 1 || got[0].Sources[0].Seller != "Booking.com" ||
			got[0].Price != 120 || got[0].NightlyPrice != 0 || got[0].TotalPrice != 0 || got[0].PriceBasis != models.PriceBasisLeadIn {
			t.Fatalf("wrong seller or inherited price basis: %+v", got)
		}
		combinedCacheSearchRows(got, scope)
		fs, _ := combinedFilters(scope)
		cached := combinedGetOffers(combinedOfferKey{ID: "321", CheckIn: req.CheckIn, CheckOut: req.CheckOut, Adults: 2, Filters: fs})
		if len(cached) != 1 || cached[0].Seller != "Booking.com" {
			t.Fatalf("out-of-scope quote cached: %+v", cached)
		}
		if rows[1].Sources[0].Seller != "Agoda" {
			t.Fatal("original rows were mutated")
		}
		scope.MaxPrice = 200
		if len(combinedFilterRows(rows, scope)) != 0 {
			t.Fatal("accepted an unknown price unit as a nightly rate")
		}
	}
}

func TestCombinedDetailNameFallbackRejectsConflictingLinkedIdentity(t *testing.T) {
	unlinked := models.HotelResult{Name: "City Hotel", Sources: []models.PriceSource{{Seller: "Unverified", Price: 99}}}
	linked := models.HotelResult{Name: "City Hotel", SourceRefs: []models.SourceRef{{URL: combinedFixtureLink}}, Sources: []models.PriceSource{{Seller: "Linked", Price: 145}}}
	for _, rows := range [][]models.HotelResult{{unlinked, linked}, {linked, unlinked}} {
		if got := combinedSearchOffersForID(rows, "888", "City Hotel"); len(got) != 0 {
			t.Fatalf("attributed ambiguous offers to the wrong property: %+v", got)
		}
		if got := combinedSearchOffersForID(rows, "321", "City Hotel"); len(got) != 1 || got[0].Seller != "Linked" {
			t.Fatalf("ignored explicit property ID: %+v", got)
		}
	}
}

func TestCombinedOversizedRefreshReplacesPreviousPrice(t *testing.T) {
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	key := combinedOfferKey{ID: "321", CheckIn: "2027-03-01", CheckOut: "2027-03-03", Adults: 2}
	combinedPutOffers(key, []models.PriceSource{{Seller: "Booking.com", Price: 89, RetrievedAt: time.Now().UTC()}})
	if len(combinedGetOffers(key)) != 1 {
		t.Fatal("failed to seed previous price")
	}
	ctx, err := detailcache.WithPricePolicy(context.Background(), map[string]any{"force_refresh": true})
	if err != nil {
		t.Fatal(err)
	}
	searches := 0
	fetch := func(_ context.Context, target, marker string) (string, error) {
		if marker == "overviewSection" {
			return combinedFixtureOverview, nil
		}
		searches++
		if searches == 1 {
			button := `<a href="/book/hotel?code=test"><span class="Ptt7-price">$131</span></a>`
			return strings.Replace(combinedFixtureSearch, "Free cancellation</div>", "Free cancellation</div>"+strings.Repeat(button, 180), 1), nil
		}
		return strings.Replace(combinedFixtureSearch, "$130", "$140", 1), nil
	}
	for i, want := range []float64{130, 140} {
		got, err := combinedReadDetails(ctx, "Grand", combinedFixtureLink, combinedFixtureParams(), fetch)
		if err != nil {
			t.Fatal(err)
		}
		d := got.(map[string]any)
		offers, _ := d["search_offers"].([]models.PriceSource)
		if d["search_offers_status"] != "observed" || len(offers) == 0 || offers[0].Price != want || searches != i+1 {
			t.Fatalf("refresh %d: status=%v, offers=%d searches=%d", i, d["search_offers_status"], len(offers), searches)
		}
		if i == 0 && (len(offers) != 181 || len(combinedGetOffers(key)) != 0) {
			t.Fatalf("oversized refresh yielded %d offers and left %d cached", len(offers), len(combinedGetOffers(key)))
		}
		ctx = context.Background()
	}
}

func TestCombinedSearchBatchInvalidatesOnlySupersededOffers(t *testing.T) {
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	req := HotelRequest{CheckIn: "2027-03-01", CheckOut: "2027-03-03", Adults: 2, Rooms: 1}
	key := combinedOfferKey{ID: "321", CheckIn: req.CheckIn, CheckOut: req.CheckOut, Adults: req.Adults}
	other := key
	other.Filters = "providers=~Agoda.com"
	combinedPutOffers(other, []models.PriceSource{{Price: 79}})
	row := models.HotelResult{SourceRefs: []models.SourceRef{{URL: combinedFixtureLink}}}
	next := models.HotelResult{SourceRefs: []models.SourceRef{{URL: strings.Replace(combinedFixtureLink, "-h321-", "-h322-", 1)}}, Sources: []models.PriceSource{{Price: 125}}}
	nextKey := key
	nextKey.ID = "322"
	for _, offers := range [][]models.PriceSource{nil, {}, {{Seller: strings.Repeat("x", 65_000), Price: 120}}} {
		combinedPutOffers(key, []models.PriceSource{{Price: 99}})
		row.Sources = offers
		combinedCacheSearchRows([]models.HotelResult{row, next}, req)
		if len(combinedGetOffers(key)) != 0 || len(combinedGetOffers(other)) != 1 || len(combinedGetOffers(nextKey)) != 1 {
			t.Fatal("batch retained superseded price or lost a different property or filter")
		}
	}
}
