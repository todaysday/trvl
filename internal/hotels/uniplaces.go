package hotels

// Uniplaces mid-term / student-housing provider.
//
// Uniplaces (https://www.uniplaces.com) lists rooms, studios and apartments for
// medium-term stays (weeks to months) — a segment traditional nightly-rate hotel
// providers (Google Hotels, Trivago, Booking) miss entirely. High value for
// relocation, student housing and extended remote-work stays.
//
// Prefer the embedded city catalog on the public HTML page. Only a shell
// page without offers requires the build-specific Next.js navigation JSON.
//
// Response shape (verified, NOT the originally-assumed `units[]`):
//   pageProps.offers.data[] (48 per page), each:
//     id                                      -> offer id (HotelID + listing URL)
//     attributes.accommodation_offer.title    -> Name
//     attributes.accommodation_offer.price.amount        (CENTS -> /100)
//     attributes.accommodation_offer.price.currency_code -> Currency
//     attributes.property.coordinates          -> [lat, lon]  (VERIFIED order:
//        Lisbon = [38.75, -9.19]; index 0 is latitude, index 1 longitude)
//     attributes.property.rent_by + accommodation_type -> room or whole property
//     attributes.property.neighbourhood.name   -> Neighborhood
//
// Listing URL is built from the offer id: /accommodation/{city}/{id} (verified
// 200). Photos carry only opaque hashes with no publicly-derivable CDN URL
// template (cdn.uniplaces.com/property-photos/<hash> returns 403, unverified),
// so ImageURL is deliberately left empty rather than shipping a guessed URL.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
	"golang.org/x/time/rate"
)

// uniplacesEnabled controls whether SearchUniplaces makes live HTTP requests.
// Disabled in the test suite (see testmain_test.go) so deterministic tests
// never fire real network calls; individual tests flip it on with a mock
// server injected via uniplacesBaseURL.
var uniplacesEnabled = true

// uniplacesBaseURL is the root of the Uniplaces site. Overridable in tests so
// an httptest.Server can stand in for the live host.
var uniplacesBaseURL = "https://www.uniplaces.com"

// uniplacesUserAgent is a desktop browser UA. Uniplaces serves the SSR JSON/HTML
// to ordinary desktop clients; no special headers are required.
const uniplacesUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) " +
	"AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"

// uniplacesLimiter enforces a conservative request rate to avoid tripping the
// edge rate limits. Only a shell page needs a second request for offers.
// Mirrors the per-provider rate.Limiter used by flights/wizzair.go.
var uniplacesLimiter = rate.NewLimiter(rate.Every(500*time.Millisecond), 2)

// uniplacesHTTPClient is a dedicated client with a sane timeout.
var uniplacesHTTPClient = &http.Client{
	Timeout: 30 * time.Second,
}

// uniplacesBuildIDRe extracts the Next.js build id from the listing page's
// __NEXT_DATA__ blob, e.g. `"buildId":"search-06e8c595..."`. The id rotates per
// deploy, so it is read dynamically rather than hardcoded.
var uniplacesNextDataRe = regexp.MustCompile(`(?s)<script\b[^>]*\sid=["']__NEXT_DATA__["'][^>]*>(.*?)</script>`)
var uniplacesBuildIDRe = regexp.MustCompile(`"buildId"\s*:\s*"([^"]+)"`)

// ---- Response types (only the fields we consume) ----

type uniplacesResponse struct {
	PageProps struct {
		Offers struct {
			Data []uniplacesOffer `json:"data"`
			Meta struct {
				TotalFound int `json:"total_found"`
			} `json:"meta"`
		} `json:"offers"`
	} `json:"pageProps"`
}

type uniplacesOffer struct {
	ID         string `json:"id"`
	Attributes struct {
		AccommodationOffer struct {
			Title          string  `json:"title"`
			Description    string  `json:"description"`
			ReviewsAverage float64 `json:"reviews_average"`
			ReviewsCount   int     `json:"reviews_count"`
			MaxGuests      int     `json:"max_guests"`
			ContractType   string  `json:"contract_type"`
			IsSoldOut      bool    `json:"is_sold_out"`
			Price          struct {
				Amount       int64  `json:"amount"` // CENTS
				CurrencyCode string `json:"currency_code"`
			} `json:"price"`
		} `json:"accommodation_offer"`
		Property struct {
			RentBy            string    `json:"rent_by"`
			AccommodationType string    `json:"accommodation_type"`
			Type              string    `json:"type"`
			Coordinates       []float64 `json:"coordinates"` // [lat, lon]
			Neighbourhood     struct {
				Name string `json:"name"`
			} `json:"neighbourhood"`
		} `json:"property"`
	} `json:"attributes"`
}

// SearchUniplaces searches Uniplaces for mid-term rooms/apartments in a city.
// It is non-fatal by contract: callers treat any error as "zero results".
// Returns nil, nil when disabled (test mode).
func SearchUniplaces(ctx context.Context, location string, opts HotelSearchOptions) ([]models.HotelResult, error) {
	if !uniplacesEnabled {
		return nil, nil
	}
	if strings.TrimSpace(location) == "" {
		return nil, fmt.Errorf("uniplaces: location is required")
	}

	city := uniplacesCitySlug(location)
	if city == "" {
		return nil, fmt.Errorf("uniplaces: could not derive city slug from %q", location)
	}

	buildID, data, err := resolveUniplacesBuildID(ctx, city)
	if err != nil {
		return nil, fmt.Errorf("uniplaces resolve: %w", err)
	}
	if data.PageProps.Offers.Data == nil {
		raw, err := fetchUniplacesOffers(ctx, buildID, city)
		if err != nil {
			return nil, fmt.Errorf("uniplaces offers: %w", err)
		}
		if err := json.Unmarshal(raw, &data); err != nil {
			return nil, fmt.Errorf("uniplaces parse: %w", err)
		}
	}
	hotels, err := uniplacesRows(data, city, opts)
	if err != nil {
		return nil, err
	}
	slog.Debug("uniplaces results", "location", location, "count", len(hotels))
	return hotels, nil
}

// uniplacesCitySlug reduces a free-text location to the single-token city slug
// Uniplaces uses in its accommodation URLs: lowercase, first path segment only
// (Uniplaces routes are /accommodation/{city}, not multi-word). e.g.
// "Lisbon, Portugal" -> "lisbon", "New York" -> "new-york".
func uniplacesCitySlug(location string) string {
	s := strings.ToLower(strings.TrimSpace(location))
	// Take the part before the first comma (drop ", Portugal" etc).
	if i := strings.IndexByte(s, ','); i >= 0 {
		s = s[:i]
	}
	var b strings.Builder
	prevHyphen := false
	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			prevHyphen = false
		case r == ' ' || r == '-' || r == '/' || r == '.':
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

// A complete city page already includes the same offers as the JSON view.
func resolveUniplacesBuildID(ctx context.Context, city string) (string, uniplacesResponse, error) {
	var page struct{ Props uniplacesResponse }
	if city == "" {
		return "", page.Props, fmt.Errorf("empty city")
	}
	body, err := uniplacesGet(ctx, uniplacesBaseURL+"/accommodation/"+city, "text/html,application/xhtml+xml")
	if err != nil {
		return "", page.Props, err
	}
	if m := uniplacesNextDataRe.FindSubmatch(body); m != nil {
		if err := json.Unmarshal(m[1], &page); err != nil {
			return "", page.Props, err
		}
		if page.Props.PageProps.Offers.Data != nil {
			return "", page.Props, nil
		}
	}
	m := uniplacesBuildIDRe.FindSubmatch(body)
	if m == nil {
		return "", page.Props, fmt.Errorf("no offers or buildId on listing page for city %q", city)
	}
	return string(m[1]), page.Props, nil
}

// fetchUniplacesOffers fetches the SSR JSON search payload for a city using the
// resolved buildId.
func fetchUniplacesOffers(ctx context.Context, buildID, city string) (json.RawMessage, error) {
	if buildID == "" {
		return nil, fmt.Errorf("empty buildId")
	}
	url := uniplacesBaseURL + "/_next/data/" + buildID + "/en/accommodation/" + city + ".json"
	body, err := uniplacesGet(ctx, url, "application/json")
	if err != nil {
		return nil, err
	}
	return json.RawMessage(body), nil
}

// uniplacesGet performs a rate-limited GET with the desktop UA and returns the
// response body. Non-2xx responses are errors.
func uniplacesGet(ctx context.Context, url, accept string) ([]byte, error) {
	if err := uniplacesLimiter.Wait(ctx); err != nil {
		return nil, fmt.Errorf("rate limiter: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", uniplacesUserAgent)
	req.Header.Set("Accept", accept)
	resp, err := uniplacesHTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("unexpected status %d for %s", resp.StatusCode, url)
	}
	if err := validateDestinationResponseURL(req.URL, effectiveResponseURL(resp)); err != nil {
		return nil, err
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20)) // 8 MiB cap
	if err != nil {
		return nil, err
	}
	return body, nil
}

// parseUniplacesOffers maps a Uniplaces search JSON payload to HotelResults.
// Skip sold-out offers and those without a positive amount and currency code.
func parseUniplacesOffers(raw json.RawMessage, city string) ([]models.HotelResult, error) {
	var resp uniplacesResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	return uniplacesRows(resp, city, HotelSearchOptions{})
}

func uniplacesRows(resp uniplacesResponse, city string, opts HotelSearchOptions) ([]models.HotelResult, error) {
	offers := resp.PageProps.Offers.Data
	if offers == nil {
		return nil, fmt.Errorf("uniplaces: missing offers.data")
	}
	if total := resp.PageProps.Offers.Meta.TotalFound; total > len(offers) || (total == 0 && len(offers) >= 48) {
		opts.markLimited("page_limit")
	}
	results := make([]models.HotelResult, 0, len(offers))
	for _, o := range offers {
		ao := o.Attributes.AccommodationOffer
		if ao.IsSoldOut || (ao.MaxGuests > 0 && opts.Guests > ao.MaxGuests) {
			continue
		}
		// property.type describes the building, even for a single room.
		property := o.Attributes.Property
		kind := strings.TrimSpace(property.Type)
		if property.RentBy == "unit" {
			switch property.AccommodationType {
			case "private":
				kind = "private_room"
			case "shared":
				kind = "shared_room"
			default:
				kind = "room"
			}
		}
		switch opts.RoomType {
		case "private_room", "shared_room":
			if kind != opts.RoomType {
				continue
			}
		case "entire_home":
			if property.RentBy != "property" {
				continue
			}
		}
		// Price is in cents; convert to a major-unit amount.
		price := float64(ao.Price.Amount) / 100.0
		if price <= 0 {
			continue
		}
		currency := strings.ToUpper(strings.TrimSpace(ao.Price.CurrencyCode))
		if currency == "" {
			continue
		}

		h := models.HotelResult{
			Name:         strings.TrimSpace(ao.Title),
			HotelID:      o.ID,
			Price:        price,
			PriceBasis:   models.PriceBasisMonthly, // a monthly rent, never a nightly rate
			Currency:     currency,
			Description:  strings.TrimSpace(ao.Description),
			Rating:       ao.ReviewsAverage,
			ReviewCount:  ao.ReviewsCount,
			PropertyType: kind,
			Neighborhood: strings.TrimSpace(o.Attributes.Property.Neighbourhood.Name),
			BookingURL:   uniplacesListingURL(city, o.ID),
		}
		if ao.MaxGuests <= 0 {
			h.PriceWarnings = []string{"occupancy_unverified"}
		}
		// coordinates are [lat, lon] (verified order).
		if coords := o.Attributes.Property.Coordinates; len(coords) == 2 {
			h.Lat = coords[0]
			h.Lon = coords[1]
		}
		if h.Name == "" {
			h.Name = "Uniplaces accommodation"
		}
		h.Sources = []models.PriceSource{{
			Provider:   "uniplaces",
			Price:      price,
			PriceBasis: models.PriceBasisMonthly, // a monthly rent, never a nightly rate
			Currency:   currency,
			BookingURL: h.BookingURL,
		}}
		results = append(results, h)
	}
	return results, nil
}

// uniplacesListingURL builds the canonical listing URL for an offer from its id.
// Verified: /accommodation/{city}/{id} returns 200.
func uniplacesListingURL(city, id string) string {
	if id == "" {
		return ""
	}
	if city == "" {
		return uniplacesBaseURL + "/accommodation/" + id
	}
	return uniplacesBaseURL + "/accommodation/" + city + "/" + id
}
