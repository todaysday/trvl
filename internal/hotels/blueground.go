package hotels

// Blueground mid-term furnished-apartment provider.
//
// Blueground (https://www.theblueground.com) lists professionally-managed
// furnished apartments for monthly stays across Europe / US / MENA.
//
// Dated searches use the public site's JSON API so currency, amenities and
// layout are applied by the source. totalMonthly includes utilities and
// recurring charges, excluding taxes. An undated lookup retains a bounded
// property hop for advertised minimum rents.

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/logredact"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/providers"
	"github.com/MikkoParkkola/trvl/internal/sources"
	"golang.org/x/text/unicode/norm"
	"golang.org/x/time/rate"
)

var bluegroundEnabled = true

var bluegroundBaseURL = "https://www.theblueground.com"

const bluegroundUserAgent = "trvl"

// bluegroundDetailLimit caps the number of per-listing detail hops per search.
var bluegroundDetailLimit = 8

var bluegroundLimiter = rate.NewLimiter(rate.Every(500*time.Millisecond), 2)

var bluegroundClient providers.Fetcher = &http.Client{
	Timeout: 15 * time.Second,
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) > 3 {
			return http.ErrUseLastResponse
		}
		return validateBluegroundDestinationResponseURL(via[0].URL, req.URL)
	},
}

var bluegroundStateRe = regexp.MustCompile(
	`(?s)window\.__INITIAL_STATE__\s*=\s*(\{.*?\})\s*;?\s*</script>`)
var bluegroundDetailRe = regexp.MustCompile(`Blueground\.pageData\s*=\s*\{\s*property:\s*`)
var bluegroundCurrencyRe = regexp.MustCompile(`^[A-Z]{3}$`)

// ---- list-page state types (only the fields we consume) ----

type bluegroundState struct {
	DatesFilter struct {
		CheckIn  string `json:"checkInDate"`
		CheckOut string `json:"checkOutDate"`
	} `json:"datesFilter"`
	PriceFilter struct {
		TotalMonthly bool `json:"totalMonthly"`
	} `json:"priceFilter"`
	Properties struct {
		Meta struct {
			Total int `json:"totalItems"`
			Page  int `json:"pageQueryParam"`
		} `json:"meta"`
		AllProperties struct {
			Main []bluegroundProperty `json:"main"`
		} `json:"allProperties"`
	} `json:"properties"`
}

type bluegroundRent struct {
	Amount      float64 `json:"amount"`
	Currency    string  `json:"currency"`
	MinDuration struct {
		Start string `json:"start"`
		End   string `json:"end"`
	} `json:"minDuration"`
}

type bluegroundProperty struct {
	Rent      bluegroundRent `json:"rent"`
	Code      string         `json:"code"`
	Name      string         `json:"name"`
	Path      string         `json:"path"`
	Bedrooms  *int           `json:"bedrooms"`
	Bathrooms *float64       `json:"bathrooms"`
	LotSize   float64        `json:"lotSize"`
	Address   struct {
		Building string  `json:"building"`
		Lng      float64 `json:"lng"`
		Lat      float64 `json:"lat"`
		City     string  `json:"city"`
		Area     string  `json:"area"`
	} `json:"address"`
}

// SearchBlueground searches Blueground for monthly furnished apartments. It is
// non-fatal by contract. Returns nil, nil when disabled (test mode).
func SearchBlueground(ctx context.Context, location string, opts HotelSearchOptions) ([]models.HotelResult, error) {
	if !bluegroundEnabled {
		return nil, nil
	}
	if strings.TrimSpace(location) == "" {
		return nil, fmt.Errorf("blueground: location is required")
	}
	slug, ok := bluegroundSlug(location)
	if !ok {
		return nil, fmt.Errorf("blueground: %q is not a Blueground market: %w", location, models.ErrNotApplicable)
	}

	slog.Debug("blueground search", "location", location, "slug", slug)
	endpoint := bluegroundBaseURL + "/" + slug
	if opts.CheckIn != "" || opts.CheckOut != "" {
		if _, _, ok := stayDates(opts); !ok {
			return nil, fmt.Errorf("blueground: invalid stay dates")
		}
		return bluegroundDatedSearch(ctx, endpoint, monthlyProviderOptions("blueground", opts))
	}

	body, err := bluegroundGet(ctx, endpoint)
	if err != nil {
		return nil, fmt.Errorf("blueground fetch: %w", err)
	}
	props, err := parseBluegroundList(body)
	if err != nil {
		return nil, fmt.Errorf("blueground parse: %w", err)
	}

	// Only coordinates and listing metadata exist before the detail hop.
	// Use them before the cap, without pretending to know unseen rents.
	if opts.Sort == "distance" && (opts.CenterLat != 0 || opts.CenterLon != 0) {
		distance := func(p bluegroundProperty) float64 {
			if p.Address.Lat == 0 && p.Address.Lng == 0 {
				return math.Inf(1)
			}
			return Haversine(opts.CenterLat, opts.CenterLon, p.Address.Lat, p.Address.Lng)
		}
		slices.SortStableFunc(props, func(a, b bluegroundProperty) int { return cmp.Compare(distance(a), distance(b)) })
	}
	results := make([]models.HotelResult, 0, len(props))
	seen := make(map[string]bool)
	failed := false
	for _, p := range props {
		if p.Path == "" || seen[p.Path] {
			continue
		}
		if len(seen) >= bluegroundDetailLimit {
			opts.markLimited("detail_limit")
			break
		}
		seen[p.Path] = true
		body, err := bluegroundGet(ctx, bluegroundDetailURL(p.Path))
		if err != nil {
			slog.Debug("blueground detail hop failed", "path", logredact.Path(p.Path), "error", logredact.Err(err))
			if len(results) == 0 {
				return nil, fmt.Errorf("blueground detail: %w", err)
			}
			opts.markLimited("detail_failed")
			break
		}
		price, currency, minStay := parseBluegroundDetail(body)
		if price <= 0 {
			failed = true
			opts.markLimited("detail_failed")
			continue
		}
		h := bluegroundMonthlyResult(p, bluegroundRent{Amount: price, Currency: currency})
		h.Description += " · Advertised minimum without dates"
		if minStay > 0 {
			h.MinStayMonths = minStay
			h.Description += fmt.Sprintf(" · %d-month min", minStay)
		}
		results = append(results, h)
	}
	if failed && len(results) == 0 {
		return nil, fmt.Errorf("blueground: no usable monthly rent in property details")
	}
	return results, nil
}

// Dated listings include all the pricing data needed for search. Do not
// substitute baseRent, an aggregate city price, or a property's undated minimum.
func bluegroundDatedSearch(ctx context.Context, endpoint string, opts HotelSearchOptions) ([]models.HotelResult, error) {
	if opts.RoomType == "private_room" || opts.RoomType == "shared_room" {
		return nil, fmt.Errorf("blueground supplies entire apartments: %w", models.ErrNotApplicable)
	}
	// The HTML search ignores currency and amenities. It is used once only
	// to obtain the actual city placeId and supported bedroom counts. Prices
	// come from the same public JSON endpoint used by the site's search UI.
	body, err := bluegroundGet(ctx, endpoint)
	if err != nil {
		return nil, fmt.Errorf("blueground city metadata: %w", err)
	}
	var metadata struct {
		Configuration struct {
			InitialData struct {
				Location struct {
					PlaceID    string `json:"placeId"`
					MarketCode string `json:"marketCode"`
					Bedrooms   []int  `json:"bedrooms"`
				} `json:"location"`
			} `json:"initialData"`
		} `json:"configuration"`
	}
	match := bluegroundStateRe.FindSubmatch(body)
	if match == nil || json.Unmarshal(match[1], &metadata) != nil {
		return nil, fmt.Errorf("blueground: missing city search metadata")
	}
	city := metadata.Configuration.InitialData.Location
	validCity := false
	for _, market := range bluegroundMarkets {
		if endpoint == bluegroundBaseURL+"/"+market.slug && strings.EqualFold(city.MarketCode, market.code) {
			validCity = true
			break
		}
	}
	if city.PlaceID == "" || !validCity {
		return nil, fmt.Errorf("blueground: city search metadata does not match the requested destination")
	}
	params := url.Values{
		"marketCode": {city.MarketCode}, "placeId": {city.PlaceID},
		"language": {"en"}, "items": {"18"},
		"checkIn":      {opts.CheckIn},
		"checkOut":     {opts.CheckOut},
		"currency":     {"USD"}, // Some markets still quote local currency. Read it from each rent.
		"totalMonthly": {"true"},
	}
	if opts.MinBedrooms > 0 && len(city.Bedrooms) > 0 {
		var bedrooms []string
		for _, n := range city.Bedrooms {
			if n >= opts.MinBedrooms {
				bedrooms = append(bedrooms, strconv.Itoa(n))
			}
		}
		if len(bedrooms) == 0 {
			return []models.HotelResult{}, nil
		}
		params.Set("bedrooms", strings.Join(bedrooms, ","))
	}
	for _, code := range sources.AmenityValues("blueground", opts.Amenities) {
		family, value, ok := strings.Cut(code, ":")
		if ok {
			if previous := params.Get(family); previous != "" {
				value = previous + "," + value
			}
			params.Set(family, value)
		}
	}
	if lo, hi, ok := nativeBudget(ctx, opts, "USD", 30); ok {
		params.Set("priceFrom", strconv.Itoa(lo))
		params.Set("priceTo", strconv.Itoa(hi))
	}
	seen := make(map[string]bool)
	var results []models.HotelResult
	maxTotal := 0
	eligible := 0
	for page := 1; ; page++ {
		if opts.MaxPages > 0 && page > opts.MaxPages {
			opts.markLimited("page_limit")
			break
		}
		// offset is a zero-based page number in the site's public API.
		params.Set("offset", strconv.Itoa(page-1))
		state, err := bluegroundDatedPage(ctx, bluegroundBaseURL+"/api/sp?"+params.Encode(), page)
		if err != nil {
			if len(results) == 0 {
				return nil, err
			}
			opts.markLimited("page_failed")
			break
		}
		maxTotal = max(maxTotal, state.Properties.Meta.Total)
		before := len(seen)
		for _, p := range state.Properties.AllProperties.Main {
			if p.Path == "" || seen[p.Path] {
				continue
			}
			seen[p.Path] = true
			if p.Bedrooms != nil && *p.Bedrooms < opts.MinBedrooms || p.Bathrooms != nil && *p.Bathrooms < float64(opts.MinBathrooms) {
				continue
			}
			eligible++
			d := p.Rent.MinDuration
			if p.Path == "" || p.Code == "" || p.Rent.Amount <= 0 || !bluegroundCurrencyRe.MatchString(p.Rent.Currency) ||
				d.Start != opts.CheckIn || d.End != opts.CheckOut {
				opts.markLimited("unpriced_or_unmatched_dates")
				continue
			}
			h := bluegroundMonthlyResult(p, p.Rent)
			if state.PriceFilter.TotalMonthly {
				h.Description += " · Includes utilities and monthly charges, excludes taxes"
			} else {
				h.Description += " · Additional monthly charges may apply"
			}
			taxesIncluded := false
			h.Sources[0].TaxesFeesIncluded = &taxesIncluded
			results = append(results, h)
		}
		if len(state.Properties.AllProperties.Main) == 0 || len(seen) == before {
			if maxTotal != len(seen) {
				opts.markLimited("catalogue_shortfall")
			} else if len(state.Properties.AllProperties.Main) > 0 {
				opts.markLimited("repeated_page")
			}
			break
		}
	}
	if len(results) == 0 && eligible > 0 {
		return nil, fmt.Errorf("blueground: no monthly rents matched the requested dates")
	}
	sortHotels(results, nativeHotelOrder(opts), opts.CenterLat, opts.CenterLon)
	return results, nil
}

func bluegroundDatedPage(ctx context.Context, endpoint string, page int) (bluegroundState, error) {
	body, err := bluegroundGet(ctx, endpoint)
	if err != nil {
		return bluegroundState{}, fmt.Errorf("blueground fetch: %w", err)
	}
	var data struct {
		TotalItems  int `json:"totalItems"`
		Destination struct {
			CityCode string `json:"cityCode"`
		} `json:"destination"`
		Properties struct {
			Main []bluegroundProperty `json:"main"`
		} `json:"properties"`
	}
	var state bluegroundState
	if err := json.Unmarshal(body, &data); err != nil || data.Properties.Main == nil {
		return state, fmt.Errorf("blueground: invalid public search response")
	}
	u, _ := url.Parse(endpoint)
	if data.Destination.CityCode == "" || !strings.EqualFold(data.Destination.CityCode, u.Query().Get("marketCode")) {
		return state, fmt.Errorf("blueground: search returned a different destination")
	}
	state.Properties.AllProperties.Main = data.Properties.Main
	state.Properties.Meta.Total, state.Properties.Meta.Page = data.TotalItems, page
	state.PriceFilter.TotalMonthly = true
	return state, nil
}

func bluegroundMonthlyResult(p bluegroundProperty, rent bluegroundRent) models.HotelResult {
	h := bluegroundBaseResult(p)
	h.Price, h.Currency, h.PriceBasis = rent.Amount, rent.Currency, models.PriceBasisMonthly
	h.Sources = []models.PriceSource{{
		Provider: "blueground", Price: h.Price, Currency: h.Currency, PriceBasis: h.PriceBasis,
		// Source dates describe an exact trip. The checked lease can extend
		// past checkout and is reported by annotateMonthlyRows instead.
		BookingURL: h.BookingURL,
	}}
	return h
}

// bluegroundCountryISO2 maps common country names and alternatives ("usa",
// "uk") to ISO 3166-1 alpha-2 codes. It feeds bluegroundCountries for the
// qualifier check, the response URL validator (which accepts a redirect only
// when it keeps both the exact city and country, as athens-greece to
// athens-gr), and HousingAnywhere's country matching.
var bluegroundCountryISO2 = map[string]string{
	"usa": "us", "united states": "us", "united states of america": "us",
	"uk": "gb", "united kingdom": "gb", "england": "gb",
	"france": "fr", "germany": "de", "austria": "at", "luxembourg": "lu",
	"switzerland": "ch", "belgium": "be", "italy": "it", "netherlands": "nl",
	"norway": "no", "sweden": "se", "croatia": "hr", "poland": "pl",
	"denmark": "dk", "cyprus": "cy", "malta": "mt", "romania": "ro",
	"hungary": "hu", "iceland": "is", "ireland": "ie", "latvia": "lv",
	"algeria": "dz", "greece": "gr", "portugal": "pt", "spain": "es",
	"turkey": "tr", "türkiye": "tr", "mexico": "mx", "czechia": "cz",
	"czech republic": "cz", "uae": "ae", "united arab emirates": "ae",
	"saudi arabia": "sa", "egypt": "eg", "japan": "jp", "israel": "il",
}

// bluegroundMarket is one city Blueground rents in: its code in Blueground's
// sitemap index, its canonical listing page, its ISO-3166 alpha-2 country, and
// the regions a user or geocoder may put after the city ("Austin, TX",
// "Paris, Île-de-France").
type bluegroundMarket struct {
	code    string
	slug    string
	country string
	regions []string
}

// bluegroundMarkets holds the 22 markets in Blueground's sitemap index
// (https://www.theblueground.com/sitemap.xml, read 2026-12-02), keyed by city
// token, with the page names Blueground itself links to. Refresh it from that
// index when Blueground opens or closes a city (TestLiveBluegroundMarkets-
// MatchSitemap reports the difference): a city missing here is reported as
// not served without any request.
var bluegroundMarkets = map[string]bluegroundMarket{
	"athens":        {"ath", "furnished-apartments-athens-greece", "gr", []string{"attica", "attiki"}},
	"austin":        {"atx", "furnished-apartments-austin-tx", "us", []string{"tx", "texas", "travis-county"}},
	"basel":         {"bsl", "furnished-apartments-basel-ch", "ch", []string{"bs", "basel-stadt", "basel-city"}},
	"berlin":        {"ber", "furnished-apartments-berlin-de", "de", nil},
	"boston":        {"bos", "furnished-apartments-boston-usa", "us", []string{"ma", "massachusetts", "suffolk-county"}},
	"cairo":         {"cai", "furnished-apartments-cairo-egypt", "eg", []string{"cairo-governorate"}},
	"chicago":       {"chi", "furnished-apartments-chicago-usa", "us", []string{"il", "illinois", "cook-county"}},
	"denver":        {"den", "furnished-apartments-denver-usa", "us", []string{"co", "colorado", "denver-county"}},
	"los-angeles":   {"lax", "furnished-apartments-los-angeles-usa", "us", []string{"ca", "california", "los-angeles-county"}},
	"miami":         {"mia", "furnished-apartments-miami-fl", "us", []string{"fl", "florida", "miami-dade-county"}},
	"new-york":      {"nyc", "furnished-apartments-new-york-usa", "us", []string{"ny", "new-york", "manhattan"}},
	"paris":         {"par", "furnished-apartments-paris-fr", "fr", []string{"ile-de-france", "idf"}},
	"prague":        {"prg", "furnished-apartments-prague-cz", "cz", []string{"hlavni-mesto-praha", "praha"}},
	"riyadh":        {"ruh", "furnished-apartments-riyadh-saudi-arabia", "sa", []string{"riyadh-province"}},
	"san-diego":     {"san", "furnished-apartments-san-diego-usa", "us", []string{"ca", "california", "san-diego-county"}},
	"san-francisco": {"sfo", "furnished-apartments-san-francisco-bay-area-usa", "us", []string{"ca", "california", "bay-area"}},
	"seattle":       {"sea", "furnished-apartments-seattle-usa", "us", []string{"wa", "washington", "king-county"}},
	"tel-aviv":      {"tlv", "furnished-apartments-tel-aviv-israel", "il", []string{"tel-aviv-district"}},
	"tokyo":         {"tyo", "furnished-apartments-tokyo", "jp", []string{"tokyo-to"}},
	"vienna":        {"vie", "furnished-apartments-vienna-at", "at", []string{"wien"}},
	"washington":    {"wdc", "furnished-apartments-washington-dc-usa", "us", []string{"dc", "district-of-columbia"}},
	"zurich":        {"zrh", "furnished-apartments-zurich-ch", "ch", []string{"zh"}},
}

// bluegroundCityAliases maps other names users type to a market key. Local
// city names (Wien, Praha) are already turned into English upstream.
var bluegroundCityAliases = map[string]string{
	"new-york-city": "new-york", "nyc": "new-york",
	"san-francisco-bay-area": "san-francisco",
	"washington-dc":          "washington", "dc": "washington",
	"tel-aviv-yafo": "tel-aviv",
}

// accepts reports whether a qualifier typed after the city fits this market:
// blank, the city's own name ("Tokyo, Tokyo"), its country, or one of its
// listed regions. Anything else ("Paris, Ontario", "Paris, Texas") may be
// another place of the same name, and a wrong-country result is worse than a
// missing one, so it rules the market out.
func (m bluegroundMarket) accepts(city, qualifier string) bool {
	if strings.TrimSpace(qualifier) == "" {
		return true
	}
	q := bluegroundToken(qualifier)
	if q == city || bluegroundCityAliases[q] == city || q == m.country || bluegroundCountries[q] == m.country {
		return q != ""
	}
	return slices.Contains(m.regions, q)
}

// bluegroundCountries maps a country token (an ISO code, trvl's English
// country name, or a common alternative such as "usa" or "uk") to its
// lowercase ISO code.
var bluegroundCountries = func() map[string]string {
	countries := make(map[string]string, 2*len(models.CountryNames)+len(bluegroundCountryISO2))
	for code, name := range models.CountryNames {
		iso := strings.ToLower(code)
		countries[iso] = iso
		countries[bluegroundToken(name)] = iso
	}
	for name, iso := range bluegroundCountryISO2 {
		countries[bluegroundToken(name)] = iso
	}
	return countries
}()

// bluegroundSlug picks the listing page for a location such as "Athens",
// "Athens, Greece" or "Austin, TX". ok is false when the location is not one
// of Blueground's markets; no page is guessed for other cities, so a 404 on a
// market page stays a failure (unexpected status) rather than "not served".
func bluegroundSlug(location string) (slug string, ok bool) {
	parts := strings.Split(location, ",")
	key := bluegroundToken(parts[0])
	if alias, found := bluegroundCityAliases[key]; found {
		key = alias
	}
	m, found := bluegroundMarkets[key]
	if !found {
		return "", false
	}
	for _, q := range parts[1:] {
		if !m.accepts(key, q) {
			return "", false
		}
	}
	return m.slug, true
}

// bluegroundFold covers letters that do not split into a base letter and an
// accent mark; every other accent is stripped by the NFD pass in
// bluegroundToken, so "Zürich" and "Hlavní město" keep all their letters.
var bluegroundFold = strings.NewReplacer("ø", "o", "æ", "ae", "ł", "l", "đ", "d", "ß", "ss")

// bluegroundToken slugifies a single free-text token to lowercase hyphenated
// ASCII (dropping accents/punctuation).
func bluegroundToken(s string) string {
	s = bluegroundFold.Replace(norm.NFD.String(strings.ToLower(strings.TrimSpace(s))))
	var b strings.Builder
	prevHyphen := false
	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			prevHyphen = false
		case r == ' ' || r == ',' || r == '-' || r == '/':
			if !prevHyphen && b.Len() > 0 {
				b.WriteByte('-')
				prevHyphen = true
			}
		case r == '.':
			// Abbreviation dots vanish, so "D.C." and "U.S.A." read as dc, usa.
		}
	}
	return strings.Trim(b.String(), "-")
}

func bluegroundDetailURL(path string) string {
	return bluegroundBaseURL + "/" + strings.TrimPrefix(strings.TrimSpace(path), "/")
}

func bluegroundGet(ctx context.Context, endpoint string) ([]byte, error) {
	if err := bluegroundLimiter.Wait(ctx); err != nil {
		return nil, fmt.Errorf("rate limiter: %w", err)
	}
	f := bluegroundClient
	if f == nil {
		return nil, fmt.Errorf("no fetcher available")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", bluegroundUserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	resp, err := f.Do(req)
	if err != nil {
		// The status is returned to callers. Avoid including the URL or dates.
		if e, ok := err.(*url.Error); ok {
			return nil, e.Err
		}
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	if err := validateBluegroundDestinationResponseURL(req.URL, effectiveResponseURL(resp)); err != nil {
		return nil, err
	}
	return io.ReadAll(io.LimitReader(resp.Body, 16<<20))
}

func validateBluegroundDestinationResponseURL(requested, effective *url.URL) error {
	if err := validateDestinationResponseURL(requested, effective); err == nil {
		return nil
	} else if requested == nil || effective == nil {
		return err
	}

	requestedCity, requestedCountry, requestedOK := splitBluegroundDestinationPath(requested.Path)
	effectiveCity, effectiveCountry, effectiveOK := splitBluegroundDestinationPath(effective.Path)
	if !requestedOK || !effectiveOK || requestedCity != effectiveCity || requestedCountry != effectiveCountry {
		return validateDestinationResponseURL(requested, effective)
	}

	canonical := *requested
	canonical.Path = effective.Path
	return validateDestinationResponseURL(&canonical, effective)
}

func splitBluegroundDestinationPath(rawPath string) (city, country string, ok bool) {
	const prefix = "/furnished-apartments-"
	slug := strings.TrimSuffix(rawPath, "/")
	slug, found := strings.CutPrefix(slug, prefix)
	if !found || slug == "" {
		return "", "", false
	}

	bestToken := ""
	bestCountry := ""
	for name, iso := range bluegroundCountryISO2 {
		for _, token := range []string{bluegroundToken(name), iso} {
			if len(token) <= len(bestToken) || !strings.HasSuffix(slug, "-"+token) {
				continue
			}
			bestToken = token
			bestCountry = iso
		}
	}
	if bestToken == "" {
		return "", "", false
	}
	city = strings.TrimSuffix(slug, "-"+bestToken)
	if city == "" {
		return "", "", false
	}
	return city, bestCountry, true
}

// parseBluegroundList extracts properties from the list page __INITIAL_STATE__.
func parseBluegroundList(html []byte) ([]bluegroundProperty, error) {
	state, err := parseBluegroundPage(html)
	return state.Properties.AllProperties.Main, err
}

func parseBluegroundPage(html []byte) (bluegroundState, error) {
	var state bluegroundState
	m := bluegroundStateRe.FindSubmatch(html)
	if m == nil {
		return state, fmt.Errorf("no __INITIAL_STATE__ found")
	}
	if err := json.Unmarshal(m[1], &state); err != nil {
		return state, fmt.Errorf("decode state: %w", err)
	}
	if state.Properties.AllProperties.Main == nil {
		return state, fmt.Errorf("missing property list")
	}
	return state, nil
}

// bluegroundBaseResult maps a list property (sans price) to a HotelResult.
func bluegroundBaseResult(p bluegroundProperty) models.HotelResult {
	id := strings.TrimSpace(p.Code)
	name := strings.TrimSpace(p.Name)
	if name == "" {
		name = "Blueground apartment"
	}
	addrParts := make([]string, 0, 3)
	if p.Address.Area != "" {
		addrParts = append(addrParts, p.Address.Area)
	}
	if p.Address.City != "" {
		addrParts = append(addrParts, p.Address.City)
	}

	descParts := []string{"Furnished apartment"}
	if p.Bedrooms != nil && *p.Bedrooms > 0 {
		descParts = append(descParts, fmt.Sprintf("%d bedrooms", *p.Bedrooms))
	}
	if p.LotSize > 0 {
		descParts = append(descParts, fmt.Sprintf("%.0f m²", p.LotSize))
	}

	layout := make(map[string]any)
	if p.Bedrooms != nil {
		layout["bedrooms"] = *p.Bedrooms
	}
	if p.Bathrooms != nil {
		layout["bathrooms"] = *p.Bathrooms
	}
	facts, _ := json.Marshal(layout)
	return models.HotelResult{
		Name:          name,
		HotelID:       id,
		Currency:      "EUR",
		Address:       strings.Join(addrParts, ", "),
		Neighborhood:  strings.TrimSpace(p.Address.Area),
		Lat:           p.Address.Lat,
		Lon:           p.Address.Lng,
		PropertyType:  "apartment",
		BookingURL:    bluegroundDetailURL(p.Path),
		Description:   strings.Join(descParts, " · "),
		PriceWarnings: []string{"occupancy_unverified"},
		SourceDetails: []models.HotelSourceDetails{{Source: "blueground", Details: facts}},
	}
}
