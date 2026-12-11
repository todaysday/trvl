package hotels

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
	"golang.org/x/time/rate"
)

// Pin each request to the property routes emitted by the search adapter.
// The first capture identifies the listing. Anyplace and Landing use slugs
// that cannot be reconstructed from the separate numeric or opaque ID.
type rentalSite struct {
	host      string
	path      *regexp.Regexp
	slugOnly  bool
	userAgent string
	limiter   *rate.Limiter
}

var rentalSites = map[string]rentalSite{
	"anyplace":        {"www.anyplace.com", regexp.MustCompile("^/(?:listing|listings/[a-zA-Z0-9_-]+)/([a-zA-Z0-9_-]+)$"), true, anyplaceUserAgent, anyplaceLimiter},
	"landing":         {"www.hellolanding.com", regexp.MustCompile("^/homes/([a-zA-Z0-9_-]+)$"), true, landingUserAgent, landingLimiter},
	"uniplaces":       {"www.uniplaces.com", regexp.MustCompile("^/accommodation/(?:[a-zA-Z0-9_-]+/)?([0-9]+)$"), false, uniplacesUserAgent, uniplacesLimiter},
	"wunderflats":     {"wunderflats.com", regexp.MustCompile("^/en/furnished-apartment/[a-zA-Z0-9_-]+/([a-zA-Z0-9_-]+)$"), false, wunderflatsUserAgent, wunderflatsLimiter},
	"housinganywhere": {"housinganywhere.com", regexp.MustCompile("^/en/rental-unit/[a-zA-Z0-9_-]+/([0-9]+)$"), false, haUserAgent, haLimiter},
	"spotahome":       {"www.spotahome.com", regexp.MustCompile("^/[a-zA-Z0-9_-]+/for-rent:apartments/([0-9]+)$"), false, spotahomeUserAgent, spotahomeLimiter},
	"flatio":          {"www.flatio.com", regexp.MustCompile(`^/rent/(?:apartment|room|house)/([0-9]+)-[\p{L}0-9_-]+$`), false, flatioUserAgent, flatioLimiter},
	"blueground":      {"www.theblueground.com", regexp.MustCompile("^/p/furnished-apartments/[a-zA-Z0-9]+-([0-9]+p?)$"), false, bluegroundUserAgent, bluegroundLimiter},
}

// RentalListingKey returns an empty key for an unsupported or conflicting
// identifier. Never turn a bare ID into a guessed property URL.
func RentalListingKey(ref models.SourceRef) string {
	site, ok := rentalSites[ref.Source]
	if !ok || ref.Namespace != "" && ref.Namespace != ref.Source {
		return ""
	}
	if ref.Source == "housinganywhere" {
		if id := HousingAnywhereListingID(ref.URL); id != "" && (ref.ID == "" || ref.ID == id) {
			return id
		}
	}
	u, err := url.Parse(ref.URL)
	if err != nil || u.Scheme != "https" || u.Host != site.host || u.User != nil ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return ""
	}
	// A Flatio neighbourhood may contain Unicode letters (e.g. Landstraße).
	// Only permit their canonical encoding, never an encoded separator.
	if u.EscapedPath() != u.Path && (ref.Source != "flatio" || u.EscapedPath() != (&url.URL{Path: u.Path}).EscapedPath()) {
		return ""
	}
	m := site.path.FindStringSubmatch(strings.TrimSuffix(u.Path, "/"))
	id := ref.ID
	if ref.Source == "blueground" {
		// Partner IDs end in upper-case P in the catalogue and lower-case p in links.
		id = strings.ToLower(id)
	}
	if m == nil || !site.slugOnly && id != "" && m[1] != id {
		return ""
	}
	// Keep the city in the identity for city-scoped slugs or numbers.
	if ref.Source == "blueground" || ref.Source == "anyplace" {
		return m[0]
	}
	return m[1]
}

// ErrNoRentalFacts means a page was returned but contained no reliable
// property-level evidence. Never promote a search snapshot to fresh details.
var ErrNoRentalFacts = errors.New("listing page supplied no identifiable rental details")

var wunderflatsGroupPath = regexp.MustCompile("^/en/furnished-apartment/g/[a-zA-Z0-9_-]+/([a-zA-Z0-9_-]+)/?$")

func wunderflatsGroupKey(u *url.URL) string {
	if u.Scheme != "https" || u.Host != rentalSites["wunderflats"].host || u.User != nil ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.EscapedPath() != u.Path {
		return ""
	}
	if m := wunderflatsGroupPath.FindStringSubmatch(u.Path); m != nil {
		return m[1]
	}
	return ""
}

func rentalDetailClient(ref models.SourceRef) *http.Client {
	return &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		// Wunderflats' durable /x/{id} redirects to a canonical slug or
		// to a building group. Check the latter's membership after reading.
		if ref.Source == "wunderflats" && len(via) == 1 {
			next := ref
			next.URL = req.URL.String()
			if key := RentalListingKey(next); key != "" && key == RentalListingKey(ref) || wunderflatsGroupKey(req.URL) != "" {
				return nil
			}
		}
		return http.ErrUseLastResponse
	}}
}

// RentalListingDetails reads one public property page without making a city
// search or treating undated metadata as a quote for the requested party.
func RentalListingDetails(ctx context.Context, ref models.SourceRef) (map[string]any, error) {
	return RentalListingDetailsForStay(ctx, ref, RentalDetailOptions{})
}
