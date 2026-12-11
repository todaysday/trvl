package hotels

// Landing (hellolanding.com) furnished mid-term apartment provider.
//
// The public city page embeds the catalog in __NEXT_DATA__. A shell page
// without serverData may still provide a build ID for Next.js navigation.
// Dated cards can quote a whole stay even when monthly_rent contains a
// nightly amount. Only compare a stay total for one exact calendar month.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
	"golang.org/x/time/rate"
)

// landingEnabled controls whether SearchLanding makes live HTTP requests.
// Disabled in the test suite (see testmain_test.go) so deterministic tests
// never fire real network calls; individual tests flip it on with a mock
// server injected via landingBaseURL.
var landingEnabled = true

// landingBaseURL is the root of the Landing site. Overridable in tests so an
// httptest.Server can stand in for the live host.
var landingBaseURL = "https://www.hellolanding.com"

// landingUserAgent is a desktop browser UA. Landing serves SSR HTML/JSON to
// ordinary desktop clients.
const landingUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) " +
	"AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"

// landingLimiter enforces a conservative request rate.
var landingLimiter = rate.NewLimiter(rate.Every(500*time.Millisecond), 2)

// landingHTTPClient is a dedicated client with a sane timeout.
var landingHTTPClient = &http.Client{
	Timeout: 30 * time.Second,
}

// landingBuildIDRe extracts the Next.js buildId from the __NEXT_DATA__ SSR
// blob, e.g. `"buildId":"qUBGx-cGXFChLQ0lNmkV2"`.
var landingBuildIDRe = regexp.MustCompile(`"buildId"\s*:\s*"([A-Za-z0-9_-]{6,})"`)

// landingMarketRe extracts the canonical market slug Landing resolved the city
// to, from serverQuery, e.g. `"market":"austin-tx"`. This handles the case
// where a bare slug ("austin") is canonicalised to "austin-tx".
var landingMarketRe = regexp.MustCompile(`"market"\s*:\s*"([a-z0-9-]{2,})"`)

var landingHomeSlugRe = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

// Some catalog ZIPs have lost their initial zero (e.g. NJ 7054).
var landingAddressStateRe = regexp.MustCompile(`,\s*([A-Z]{2})(\s+\d{4,5}(-\d{4})?)?\s*$`)

// ---- Response types (only the fields we consume) ----

type landingNextData struct {
	BuildID string                `json:"buildId"`
	Props   landingSearchResponse `json:"props"`
}

type landingSearchResponse struct {
	PageProps struct {
		ServerQuery struct{ Market string } `json:"serverQuery"`
		ServerData  *landingServerData      `json:"serverData"`
	} `json:"pageProps"`
}

type landingServerData struct {
	HomeGroups    []landingHomeGroup `json:"home_groups"`
	DurationLabel string             `json:"duration_label"`
	CurrentPage   int                `json:"current_page"`
	TotalPages    int                `json:"total_pages"`
	TotalResults  int                `json:"total_results"`
}

type landingHomeGroup struct {
	Key   string        `json:"key"`
	Homes []landingHome `json:"homes"`
}

type landingHome struct {
	ID                          int64             `json:"id"`
	Name                        string            `json:"name"`
	Bedrooms                    int               `json:"bedrooms"`
	Baths                       string            `json:"baths"`
	SquareFootage               int               `json:"square_footage"`
	Price                       float64           `json:"price"`
	DiscountPrice               float64           `json:"discount_price"`
	MonthlyRent                 float64           `json:"monthly_rent"`
	DisplayPriceWithoutDiscount float64           `json:"display_price_without_discount"`
	DisplayPriceWithDiscount    float64           `json:"display_price_with_discount"`
	DisplayPriceLabel           string            `json:"display_price_label"`
	DurationLabel               string            `json:"duration_label"`
	Monthly                     *bool             `json:"monthly"`
	StartDate                   string            `json:"start_date_or_first_available_start_date"`
	EndDate                     string            `json:"end_date_or_first_available_end_date"`
	Currency                    string            `json:"currency"`
	MinimumNightlyStay          int               `json:"minimum_nightly_stay"`
	Slug                        string            `json:"slug"`
	Address                     string            `json:"address"`
	Street                      string            `json:"street"`
	Market                      string            `json:"market"`
	PropertyName                string            `json:"property_name"`
	PetsAllowed                 bool              `json:"pets_allowed"`
	HomeImage                   string            `json:"home_image"`
	HomeImages                  []landingImage    `json:"home_images"`
	DynamicImages               []landingDynImage `json:"dynamic_images"`
}

type landingImage struct {
	URL string `json:"url"`
}

type landingDynImage struct {
	DynamicImageURL string `json:"dynamic_image_url"`
}

// SearchLanding reads the public catalog. Guest capacity is not part of
// the catalog query, so a dated listing is still an unverified alternative.
func SearchLanding(ctx context.Context, location string, opts HotelSearchOptions) ([]models.HotelResult, error) {
	if !landingEnabled {
		return nil, nil
	}
	if strings.TrimSpace(location) == "" {
		return nil, fmt.Errorf("landing: location is required")
	}
	if !landingServesCity(location) {
		return nil, fmt.Errorf("landing lists US homes only, not %q: %w", location, models.ErrNotApplicable)
	}

	opts = monthlyProviderOptions("landing", opts)
	params := url.Values{}
	if opts.CheckIn != "" || opts.CheckOut != "" {
		if _, _, ok := stayDates(opts); !ok {
			return nil, fmt.Errorf("landing: invalid stay dates")
		}
		params.Set("startDate", opts.CheckIn)
		params.Set("endDate", opts.CheckOut)
	}
	switch nativeHotelOrder(opts) {
	case "price", "cheapest", "price_low_to_high":
		params.Set("sortBy", "price_asc")
	case "expensive", "price_high_to_low":
		params.Set("sortBy", "price_desc")
	}

	slug := landingSlug(location)
	// A bare city may cover a metro area across state lines. Restrict an
	// explicitly qualified market (e.g. New York, NY), not its redirect.
	state := ""
	if i := strings.LastIndexByte(slug, '-'); i >= 0 && len(slug)-i == 3 {
		state = strings.ToUpper(slug[i+1:])
	}
	limit := min(max(opts.MaxPages, 1), maxPages)
	seen := make(map[string]bool)
	var hotels []models.HotelResult
	for page := 1; ; page++ {
		if page > 1 {
			params.Set("page", strconv.Itoa(page))
		}
		data, market, err := landingCatalog(ctx, slug, params)
		if err == nil && data.CurrentPage != 0 && data.CurrentPage != page {
			err = fmt.Errorf("landing: expected page %d, got %d", page, data.CurrentPage)
		}
		var rows []models.HotelResult
		if err == nil {
			rows, err = parseLandingHomes(data, opts)
		}
		if err != nil {
			if len(hotels) == 0 {
				return nil, err
			}
			opts.markLimited("page_failed")
			break
		}
		slug = market
		before := len(seen)
		for _, h := range rows {
			if !seen[h.HotelID] {
				seen[h.HotelID] = true
				if state != "" {
					if match := landingAddressStateRe.FindStringSubmatch(h.Address); match != nil && match[1] != state {
						continue
					}
				}
				hotels = append(hotels, h)
			}
		}
		if page > 1 && len(rows) > 0 && len(seen) == before {
			opts.markLimited("repeated_page")
			break
		}
		if page >= data.TotalPages || page >= limit || len(rows) == 0 {
			if page < data.TotalPages || len(seen) < data.TotalResults {
				opts.markLimited("page_limit")
			}
			break
		}
	}
	// Landing sorts base rents. Fees and discounts can change their order.
	switch params.Get("sortBy") {
	case "price_asc":
		sortHotels(hotels, "price", 0, 0)
	case "price_desc":
		sortHotels(hotels, "expensive", 0, 0)
	}
	slog.Debug("landing results", "location", location, "count", len(hotels))
	return hotels, nil
}

func landingCatalog(ctx context.Context, slug string, params url.Values) (*landingServerData, string, error) {
	page, err := resolveLandingBuild(ctx, slug, params)
	if err != nil {
		return nil, "", fmt.Errorf("landing: %w", err)
	}
	market := page.Props.PageProps.ServerQuery.Market
	if page.Props.PageProps.ServerData == nil {
		raw, err := fetchLandingSearch(ctx, page.BuildID, market, params)
		if err != nil {
			return nil, "", fmt.Errorf("landing catalog: %w", err)
		}
		var response landingSearchResponse
		if err := json.Unmarshal(raw, &response); err != nil {
			return nil, "", fmt.Errorf("landing catalog: %w", err)
		}
		if canonical := response.PageProps.ServerQuery.Market; canonical != "" && canonical != market {
			return nil, "", fmt.Errorf("landing: destination scope: got %q for %q", canonical, market)
		}
		page.Props = response
	}
	data := page.Props.PageProps.ServerData
	if data == nil || data.HomeGroups == nil {
		return nil, "", fmt.Errorf("landing: missing catalog home_groups")
	}
	return data, market, nil
}

// landingServesCity reports whether Landing, which lists US homes only, can
// serve the city: false when every airport the city resolves to is outside
// the US. A city trvl knows no airports for is still tried.
func landingServesCity(location string) bool {
	airports := models.ResolveCityToAirports(location)
	if len(airports) == 0 {
		return true
	}
	for _, code := range airports {
		if models.AirportCountry(code) == "US" {
			return true
		}
	}
	return false
}

// landingSlug converts a free-text location into the URL slug Landing uses for
// its city search pages: lowercase, spaces/commas/dots collapsed to single
// hyphens, ASCII-only path-safe. e.g. "Austin, TX" -> "austin-tx".
func landingSlug(location string) string {
	s := strings.ToLower(strings.TrimSpace(location))
	var b strings.Builder
	prevHyphen := false
	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			prevHyphen = false
		case r == ' ' || r == ',' || r == '-' || r == '/' || r == '.':
			if !prevHyphen && b.Len() > 0 {
				b.WriteByte('-')
				prevHyphen = true
			}
		default:
			// drop other characters (accents, punctuation)
		}
	}
	return strings.Trim(b.String(), "-")
}

// Keep both query parameters and the canonical city when paging or falling
// back to the Next.js navigation payload. A complete page needs no build ID.
func resolveLandingBuild(ctx context.Context, slug string, params url.Values) (landingNextData, error) {
	var page landingNextData
	if slug == "" {
		return page, fmt.Errorf("empty slug")
	}
	requested, err := url.Parse(landingBaseURL + "/s/" + slug + "/apartments/furnished")
	if err != nil {
		return page, err
	}
	requested.RawQuery = params.Encode()
	body, effectiveURL, err := landingGetWithEffectiveURL(ctx, requested.String(), "text/html,application/xhtml+xml")
	if err != nil {
		return page, err
	}
	if m := landingNextDataRe.FindSubmatch(body); m != nil {
		if err := json.Unmarshal(m[1], &page); err != nil {
			return page, fmt.Errorf("invalid __NEXT_DATA__: %w", err)
		}
	}
	if page.Props.PageProps.ServerData == nil && page.BuildID == "" {
		page.BuildID = landingExtractBuildID(body)
		if page.BuildID == "" {
			return page, fmt.Errorf("no catalog or buildId found for slug %q", slug)
		}
	}
	market := page.Props.PageProps.ServerQuery.Market
	if market == "" {
		market = slug
		if m := landingMarketRe.FindSubmatch(body); m != nil {
			market = string(m[1])
		}
		page.Props.PageProps.ServerQuery.Market = market
	}
	if !landingCanonicalMarketMatches(slug, market) {
		return page, fmt.Errorf("destination scope: canonical market %q does not match requested slug %q", market, slug)
	}
	if err := validateDestinationResponseURL(requested, effectiveURL); err != nil {
		requested.Path = "/s/" + market + "/apartments/furnished"
		if err := validateDestinationResponseURL(requested, effectiveURL); err != nil {
			return page, err
		}
	}
	return page, nil
}

func landingCanonicalMarketMatches(requested, canonical string) bool {
	if canonical == requested {
		return true
	}
	suffix, ok := strings.CutPrefix(canonical, requested+"-")
	if !ok || len(suffix) != 2 {
		return false
	}
	for _, r := range suffix {
		if r < 'a' || r > 'z' {
			return false
		}
	}
	return true
}

// Fallback for deployments with a bare build ID outside the usual script.
func landingExtractBuildID(body []byte) string {
	if m := landingBuildIDRe.FindSubmatch(body); m != nil {
		return string(m[1])
	}
	return ""
}

// fetchLandingSearch fetches the _next/data search JSON for a build + market.
func fetchLandingSearch(ctx context.Context, buildID, market string, params url.Values) (json.RawMessage, error) {
	if buildID == "" || market == "" {
		return nil, fmt.Errorf("empty buildId or market")
	}
	query := url.Values{"market": {market}, "searchType": {"furnished"}}
	for key, values := range params {
		query[key] = values
	}
	rawURL := fmt.Sprintf("%s/_next/data/%s/s/%s/apartments/furnished.json?%s",
		landingBaseURL, url.PathEscape(buildID), market, query.Encode())
	body, err := landingGet(ctx, rawURL, "application/json")
	if err != nil {
		return nil, err
	}
	return json.RawMessage(body), nil
}

// landingGet performs a rate-limited GET with the desktop UA and returns the
// response body. Non-2xx responses are errors.
func landingGet(ctx context.Context, rawURL, accept string) ([]byte, error) {
	body, effectiveURL, err := landingGetWithEffectiveURL(ctx, rawURL, accept)
	if err != nil {
		return nil, err
	}
	requestedURL, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	if err := validateDestinationResponseURL(requestedURL, effectiveURL); err != nil {
		return nil, err
	}
	return body, nil
}

func landingGetWithEffectiveURL(ctx context.Context, rawURL, accept string) ([]byte, *url.URL, error) {
	if err := landingLimiter.Wait(ctx); err != nil {
		return nil, nil, fmt.Errorf("rate limiter: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", landingUserAgent)
	req.Header.Set("Accept", accept)
	resp, err := landingHTTPClient.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, nil, fmt.Errorf("unexpected status %d for %s", resp.StatusCode, rawURL)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20)) // 8 MiB cap
	if err != nil {
		return nil, nil, err
	}
	if resp.Request == nil {
		return body, nil, nil
	}
	return body, resp.Request.URL, nil
}

// Keep only the requested market and dates. Landing also sends unrelated
// homes in "additional_homes" and later dates in "available_in_the_future".
func parseLandingHomes(data *landingServerData, opts HotelSearchOptions) ([]models.HotelResult, error) {
	var results []models.HotelResult
	rawCount := 0
	main := false
	for _, g := range data.HomeGroups {
		if g.Key != "main" {
			continue
		}
		main = true
		if g.Homes == nil {
			return nil, fmt.Errorf("landing: missing main homes")
		}
		rawCount += len(g.Homes)
		for _, h := range g.Homes {
			price := landingMonthlyQuote(h, data.DurationLabel, opts)
			if price <= 0 || h.ID <= 0 || !landingHomeSlugRe.MatchString(h.Slug) {
				continue
			}
			name := strings.TrimSpace(h.Name)
			if name == "" {
				name = strings.TrimSpace(h.PropertyName)
			}
			if name == "" {
				name = "Landing furnished apartment"
			}
			res := models.HotelResult{
				Name:            name,
				HotelID:         landingID(h),
				Price:           price,
				Currency:        "USD",
				Address:         landingAddress(h),
				Description:     landingDescription(h),
				BookingURL:      landingBookingURL(h.Slug),
				ImageURL:        landingImageURL(h),
				Lat:             0, // not present in payload; aggregator geocodes
				Lon:             0,
				PropertyType:    "apartment",
				PriceBasis:      models.PriceBasisMonthly,
				MinStayNights:   h.MinimumNightlyStay,
				PriceConfidence: models.PriceConfidenceUnverified,
				PriceWarnings:   []string{"occupancy_unverified", "metro_area_results"},
			}
			res.Amenities = landingAmenities(h)
			res.Sources = []models.PriceSource{{
				Provider:        "landing",
				Price:           price,
				Currency:        "USD",
				BookingURL:      res.BookingURL,
				PriceBasis:      models.PriceBasisMonthly,
				PriceConfidence: models.PriceConfidenceUnverified,
			}}
			results = append(results, res)
		}
	}
	if (!main && len(data.HomeGroups) != 0) || (data.TotalResults > 0 && rawCount == 0) {
		return nil, fmt.Errorf("landing: missing main catalog group")
	}
	if rawCount > 0 && len(results) == 0 {
		return nil, fmt.Errorf("landing: no usable USD monthly quotes for the requested dates")
	}
	if len(results) < rawCount {
		opts.markLimited("invalid_listings")
	}
	return results, nil
}

// For 31 nights Landing can put a nightly amount in *both* price and
// monthly_rent. Only the displayed total for that exact calendar month is
// comparable. Longer rentals normally have a genuine per-month display.
func landingMonthlyQuote(h landingHome, unit string, opts HotelSearchOptions) float64 {
	if h.Currency != "" && !strings.EqualFold(h.Currency, "USD") {
		return 0
	}
	if opts.CheckIn != "" && (h.StartDate != opts.CheckIn || h.EndDate != opts.CheckOut) {
		return 0
	}
	label := strings.TrimSpace(h.DisplayPriceLabel)
	if unit == "night" || h.DurationLabel == "/night" || h.Monthly != nil && !*h.Monthly {
		ci, co, ok := stayDates(opts)
		if !ok || !co.Equal(addCalendarMonths(ci, 1)) || label != fmt.Sprintf("for %d nights", int(co.Sub(ci).Hours()/24)) {
			return 0
		}
		if h.DisplayPriceWithDiscount > 0 {
			return h.DisplayPriceWithDiscount
		}
		return h.DisplayPriceWithoutDiscount
	}
	if unit != "" && unit != "month" || h.DurationLabel != "" && h.DurationLabel != "/mo" || label != "" && label != "per month" {
		return 0
	}
	if unit == "" && h.DurationLabel == "" && label == "" && h.Monthly == nil {
		return 0
	}
	return landingPrice(h)
}

// Use the public card amount including displayed fees before base rent.
func landingPrice(h landingHome) float64 {
	switch {
	case h.DisplayPriceWithDiscount > 0:
		return h.DisplayPriceWithDiscount
	case h.DisplayPriceWithoutDiscount > 0:
		return h.DisplayPriceWithoutDiscount
	case h.Price > 0:
		return h.Price
	case h.DiscountPrice > 0:
		return h.DiscountPrice
	case h.MonthlyRent > 0:
		return h.MonthlyRent
	}
	return 0
}

// landingID returns a stable provider-scoped home id.
func landingID(h landingHome) string {
	if h.ID > 0 {
		return fmt.Sprintf("landing-%d", h.ID)
	}
	if h.Slug != "" {
		return "landing-" + h.Slug
	}
	return ""
}

// landingAddress prefers the full address, falling back to street + market.
func landingAddress(h landingHome) string {
	if a := strings.TrimSpace(h.Address); a != "" {
		return a
	}
	parts := make([]string, 0, 2)
	if s := strings.TrimSpace(h.Street); s != "" {
		parts = append(parts, s)
	}
	if m := strings.TrimSpace(h.Market); m != "" {
		parts = append(parts, m)
	}
	return strings.Join(parts, ", ")
}

// landingBookingURL builds the public listing URL for a home slug.
func landingBookingURL(slug string) string {
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return ""
	}
	return landingBaseURL + "/homes/" + slug
}

// landingImageURL picks the best available image. Landing image links are
// already absolute (https://files.hellolanding.com/...).
func landingImageURL(h landingHome) string {
	if u := strings.TrimSpace(h.HomeImage); u != "" {
		return u
	}
	for _, im := range h.HomeImages {
		if u := strings.TrimSpace(im.URL); u != "" {
			return u
		}
	}
	for _, im := range h.DynamicImages {
		if u := strings.TrimSpace(im.DynamicImageURL); u != "" {
			return u
		}
	}
	return ""
}

// landingAmenities surfaces a few structured facts as amenity tags so the
// merge/render layers can show them. Furnished is implicit for every Landing
// unit; month-to-month flags the flexible mid-term lease.
func landingAmenities(h landingHome) []string {
	am := []string{"Furnished", "Month-to-month"}
	if h.PetsAllowed {
		am = append(am, "Pets allowed")
	}
	return am
}

// landingDescription summarises the unit's size facts (bedrooms, baths, area)
// as a short human-readable tagline. Returns "" when no facts are present.
func landingDescription(h landingHome) string {
	parts := make([]string, 0, 3)
	if h.Bedrooms > 0 {
		parts = append(parts, fmt.Sprintf("%d bedroom", h.Bedrooms))
	} else if h.Bedrooms == 0 {
		parts = append(parts, "Studio")
	}
	if b := strings.TrimSpace(h.Baths); b != "" && b != "0" && b != "0.0" {
		parts = append(parts, b+" bath")
	}
	if h.SquareFootage > 0 {
		parts = append(parts, fmt.Sprintf("%d sq ft", h.SquareFootage))
	}
	return strings.Join(parts, ", ")
}
