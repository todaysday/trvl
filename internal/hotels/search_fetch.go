package hotels

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/MikkoParkkola/trvl/internal/batchexec"
	"github.com/MikkoParkkola/trvl/internal/logredact"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

// hotelCityAliases maps common English city names to the form Google Hotels
// resolves; the table lives in models so address matching shares it.
var hotelCityAliases = models.CityAliases

// englishCityNames maps each local form in hotelCityAliases back to the
// English name ("wien" -> "Vienna"), which the side providers' slugs expect.
var englishCityNames = func() map[string]string {
	m := make(map[string]string, len(hotelCityAliases))
	for english, local := range hotelCityAliases {
		m[strings.ToLower(local)] = strings.ToUpper(english[:1]) + english[1:]
	}
	return m
}()

// englishHotelCity canonicalises a local city name to English at search
// entry. Passthrough for every other location.
func englishHotelCity(location string) string {
	if english, ok := englishCityNames[strings.ToLower(strings.TrimSpace(location))]; ok {
		return english
	}
	return location
}

// normalizeHotelCity replaces known English city names with the form Google
// Hotels expects. Passthrough for other cities. Only the Google fetch uses it.
func normalizeHotelCity(location string) string {
	if mapped, ok := hotelCityAliases[strings.ToLower(strings.TrimSpace(location))]; ok {
		return mapped
	}
	return location
}

// maxPages is the maximum number of paginated requests per sort order.
// Each page returns ~20-26 hotels; 3 sort orders x 3 pages = up to ~180 unique.
// Kept at 3 per sort to limit total requests (9 max) and avoid 429 rate limits.
const maxPages = 3

// pageSize is the offset step between paginated requests. Google Travel
// Hotels returns ~20 results per page and uses a "start" query parameter
// for offset-based pagination.
const pageSize = 20

// googleSortOrders are the Google Hotels &sort= parameter values used to
// diversify results. The primary sort (empty string = Google's default
// relevance) is always fetched first. Additional sort orders pull in hotels
// that rank differently, significantly increasing unique coverage.
//
// Known values: 3=highest rated, 4=most reviewed, 8=price low-to-high.
var googleSortOrders = []string{"", "3", "8"}

// hotelSearchKey builds a singleflight dedup key from every option that can
// affect fetched, enriched, or post-filtered hotel results.
func hotelSearchKey(location string, opts HotelSearchOptions) string {
	// Marshal a normalized copy so new exported filters automatically take part
	// in both singleflight and per-request cache keys. Private query state needs
	// an explicit field. The private page coverage sink is output-only.
	opts.Amenities = normalizedHotelSearchAmenities(opts.Amenities)
	sort.Strings(opts.Amenities)
	opts.Brand = strings.ToLower(strings.TrimSpace(opts.Brand))
	opts.Currency = strings.ToUpper(opts.Currency)
	config := sources.ConfigurationKey()
	// The native cap of three is unsafe for OpenBNB (up to five) and
	// PriceWin (up to twenty). Some rental catalogues default to a single
	// page, even in a mixed search with other sources.
	bridge := (len(opts.Sources) > 0 || config != "none") &&
		(sources.Allows(opts.Sources, "openbnb") || sources.Allows(opts.Sources, "pricewin"))
	preserveCap := bridge || sources.Allows(opts.Sources, "hostelworld") || sources.Allows(opts.Sources, "trivago") || sources.Allows(opts.Sources, "blueground") || sources.Allows(opts.Sources, "wunderflats")
	onePageDefault := sources.Allows(opts.Sources, "flatio") || allowsMonthly(opts) &&
		(sources.Allows(opts.Sources, "housinganywhere") || sources.Allows(opts.Sources, "blueground") ||
			sources.Allows(opts.Sources, "landing") || sources.Allows(opts.Sources, "spotahome"))
	if !preserveCap && onePageDefault && opts.MaxPages <= 0 {
		opts.MaxPages = 0
	} else if !preserveCap && sources.Allows(opts.Sources, "agoda") {
		opts.MaxPages = min(5, max(1, opts.MaxPages))
	} else if !preserveCap {
		opts.MaxPages = hotelPageLimit(opts.MaxPages)
	}
	key := struct {
		SourceConfig, Location, PropertyQuery string
		GoogleLookup                          bool
		Options                               HotelSearchOptions
	}{config, location, opts.propertyQuery, opts.googleLookup, opts}
	data, err := json.Marshal(key)
	if err != nil {
		return fmt.Sprintf("hotel|%s|%s|%s|%s|%d|%s|stay=%d", location, opts.propertyQuery, opts.CheckIn, opts.CheckOut, opts.Guests, opts.Currency, opts.StayTerm)
	}
	return "hotel|" + string(data)
}

func normalizedHotelSearchAmenities(amenities []string) []string {
	normalized := make([]string, 0, len(amenities))
	for _, amenity := range amenities {
		amenity = strings.ToLower(strings.TrimSpace(amenity))
		if amenity != "" {
			normalized = append(normalized, amenity)
		}
	}
	return normalized
}

func hotelPageLimit(requested int) int {
	return min(max(requested, 1), maxPages)
}

// fetchHotelPage fetches a single page of hotel results at the given offset.
// offset=0 is the first page, offset=20 is the second, etc.
// googleSort is the Google Hotels &sort= parameter value ("" for default).
func fetchHotelPage(ctx context.Context, client *batchexec.Client, location string, opts HotelSearchOptions, offset int, googleSort string) ([]models.HotelResult, error) {
	pr, err := fetchHotelPageFull(ctx, client, location, opts, offset, googleSort)
	if err != nil {
		return nil, err
	}
	return pr.Hotels, nil
}

// googleConsentCookie is the cookie string sent on consent-bypass retries.
//
// Google's EU consent gate is gated by two cookies:
//   - SOCS: a base64-encoded proto that records the user's consent choice.
//     The value below decodes to "accept all" with no personalisation (a
//     valid consent record Google itself generates). It bypasses the redirect
//     to consent.google.com without granting ad-tracking consent.
//   - CONSENT: the older fallback cookie still honoured by some Google
//     front-ends.
//
// Both cookies are domain=.google.com and do not carry session secrets; they
// are safe to pre-seed and contain no personally-identifiable information.
const googleConsentCookie = "SOCS=CAESNQgDEitib3FfdW5kZWZpbmVkX2NvbnNlbnRfYm9keV9lbl9nYl92M18xNzI2NjI4MDgQlYoBGgYIgJCLsgY; CONSENT=YES+srp.gws-20230810-0-RC1.en+FX"

// isGoogleConsentPage reports whether the response body is Google's EU
// consent/cookie-wall page rather than a real search-results page.
func isGoogleConsentPage(body []byte) bool {
	s := string(body)
	return strings.Contains(s, "consent.google.com") ||
		strings.Contains(s, "action=\"https://consent.google.") ||
		strings.Contains(s, "id=\"SOCS\"") ||
		(strings.Contains(s, "SOCS") && strings.Contains(s, "consentheading"))
}

// fetchHotelPageFull fetches a single page and returns the full parseResult
// including metadata like total available count.
// googleSort is the Google Hotels &sort= parameter value ("" for default).
func fetchHotelPageFull(ctx context.Context, client *batchexec.Client, location string, opts HotelSearchOptions, offset int, googleSort string) (parseResult, error) {
	travelURL := buildTravelURL(location, opts)
	if googleSort != "" {
		travelURL += "&sort=" + googleSort
	}
	if offset > 0 {
		travelURL += "&start=" + strconv.Itoa(offset)
	}

	status, body, err := client.GetStealth(ctx, travelURL, opts.Stealth)
	if err != nil {
		return parseResult{}, googleCallErr("hotel search request", err)
	}

	if status == 403 {
		return parseResult{}, batchexec.ErrBlocked
	}
	// A 429 or a 200 quota body armed the client's cooldown.
	if status == http.StatusTooManyRequests {
		// Count actual responses only. A local cooldown skip sends no request.
		HotelRateManager.Record429("google")
	}
	if batchexec.QuotaRefusal(status, body) {
		return parseResult{}, googleCooldownErr(ctx, client, "google hotel search", status)
	}
	if status != 200 {
		return parseResult{}, fmt.Errorf("hotel search returned status %d", status)
	}
	if len(body) < 1000 {
		return parseResult{}, fmt.Errorf("hotel search returned empty response")
	}

	// Detect Google's EU consent/cookie-wall page. When Google redirects EU
	// users to consent.google.com the response body contains distinctive
	// markers instead of the AF_initDataCallback hotel data. Retry once with
	// pre-seeded consent cookies to bypass the wall transparently.
	if isGoogleConsentPage(body) {
		slog.Info("google consent page detected, retrying with consent cookies")
		status2, body2, err2 := client.GetWithCookie(ctx, travelURL, googleConsentCookie)
		if status2 == http.StatusTooManyRequests {
			HotelRateManager.Record429("google")
		}
		switch {
		case err2 != nil && errors.Is(err2, batchexec.ErrRefused):
			return parseResult{}, googleCallErr("hotel search consent retry", err2)
		case err2 == nil && batchexec.QuotaRefusal(status2, body2):
			return parseResult{}, googleCooldownErr(ctx, client, "google hotel search consent retry", status2)
		case err2 == nil && (status2 == http.StatusForbidden || status2 == http.StatusServiceUnavailable):
			// Preserve the block or outage reason on the retry.
			return parseResult{}, fmt.Errorf("google hotel search consent retry returned HTTP %d: %w", status2, models.ErrRateLimited)
		}
		if err2 == nil && status2 == 200 && len(body2) >= 1000 && !isGoogleConsentPage(body2) {
			body = body2
		} else {
			slog.Warn("consent cookie retry did not bypass consent page",
				"status", status2, "err", logredact.Err(err2))
			return parseResult{}, fmt.Errorf("google consent page: unable to bypass (EU cookie wall)")
		}
	}

	pr := parseHotelsFromPageFull(string(body), opts.Currency)
	for i := range pr.Hotels {
		for j := range pr.Hotels[i].Sources {
			q := &pr.Hotels[i].Sources[j]
			// Only compare echoed dates. An ad with no dates can remain a
			// display-only lead-in, with neither nightly nor stay totals.
			if q.CheckIn != "" || q.CheckOut != "" {
				q.RequestedCheckIn, q.RequestedCheckOut = opts.CheckIn, opts.CheckOut
			}
		}
	}
	if perr := hotelParseFailure(len(pr.Hotels), pr.TotalAvailable); perr != nil {
		// Google's own metadata claims hotels exist but the decoder produced
		// none — the entry shape rotated. Surface a typed parse failure so
		// ClassifyProviderError maps it to StatusFailed and the breaker counts
		// it, instead of a lie that masquerades as a healthy empty result.
		return parseResult{}, perr
	}

	// An empty result with TotalAvailable == 0 is an honest no-hit: return it as
	// a successful empty parseResult so the caller maps the zero count to
	// StatusCheckedNoHit rather than a false provider failure.
	// ponytail: TotalAvailable == 0 cannot distinguish a genuinely empty page
	// from a total page-shape loss; acceptable because partial rotations (the
	// common case) keep TotalAvailable > 0 and are caught above.
	return pr, nil
}

// buildHotelBookingURL opens the same stay without discovery-only filters.
func buildHotelBookingURL(location string, opts HotelSearchOptions) string {
	query := googleHTMLQuery(location+" hotels", opts)
	return "https://www.google.com/travel/hotels/" + url.PathEscape(location) + "?" + query.Encode()
}

// buildTravelURL constructs the Google Travel Hotels search URL.
func buildTravelURL(location string, opts HotelSearchOptions) string {
	encoded := url.PathEscape(location)
	query := googleHTMLQuery(location, opts)

	// Server-side filters — let Google do the heavy lifting.
	// Client-side filterHotels() remains as a safety net.
	if opts.MinPrice > 0 {
		query.Set("min_price", strconv.FormatFloat(opts.MinPrice, 'f', 0, 64))
	}
	if opts.MaxPrice > 0 {
		query.Set("max_price", strconv.FormatFloat(opts.MaxPrice, 'f', 0, 64))
	}
	if opts.Stars > 0 {
		query.Set("class", strconv.Itoa(opts.Stars))
	}
	if opts.MinRating > 0 {
		// Google's rating param is on 0-10 scale (same as our internal scale).
		query.Set("rating", strconv.FormatFloat(opts.MinRating, 'f', 0, 64))
	}
	// Only a cap tighter than the default goes to Google: at the default and
	// wider, Google returns its normal set so trvl can filter and count every
	// farther hotel itself (farther_omitted).
	if SendsGoogleRadius(opts.MaxDistanceKm) {
		// Google uses meters for the lrad (location radius) parameter.
		query.Set("lrad", strconv.FormatFloat(opts.MaxDistanceKm*1000, 'f', 0, 64))
	}
	if opts.FreeCancellation {
		query.Set("fc", "1")
	}
	if opts.RefundableRequired {
		query.Set("refundable", "1")
	}
	if ptype := propertyTypeCode(opts.PropertyType); ptype != "" {
		query.Set("ptype", ptype)
	}
	if opts.EcoCertified {
		query.Set("ecof", "1")
	}

	return "https://www.google.com/travel/hotels/" + encoded + "?" + query.Encode()
}
