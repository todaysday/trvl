package travelmcp

import (
	"cmp"
	"context"
	"os"

	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/destinations"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/scraper"
	"github.com/MikkoParkkola/trvl/internal/sources"
	"golang.org/x/net/html"
)

var combinedLocation = regexp.MustCompile(`^[A-Za-z0-9]+(?:[ ,_-]+[A-Za-z0-9]+)*$`)
var combinedSiteCode = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,79}$`)
var combinedSearchPath = regexp.MustCompile(`^/hotels/([^/]+)-[cp]([0-9]+)(?:-h[0-9]+)?/([0-9]{4}-[0-9]{2}-[0-9]{2})/([0-9]{4}-[0-9]{2}-[0-9]{2})/([0-9]+)adults$`)
var combinedSlugChars = regexp.MustCompile(`[^A-Za-z0-9]+`)
var combinedNumericID = regexp.MustCompile(`^[0-9]+$`)

const combinedHotelNamespace = "hotelscombined_hotel"

type combinedDestination struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayname"`
	CityName    string `json:"cityname"`
	LocType     string `json:"loctype"`
}

type combinedRendered struct {
	Name         string   `json:"name"`
	DetailURL    string   `json:"detail_url"`
	Price        string   `json:"price"`
	Seller       string   `json:"seller"`
	Images       []string `json:"images"`
	Rating       float64
	ReviewCount  int
	Stars        int
	Neighborhood string
	Offers       []combinedOffer
	PriceTerms   string
	PriceBasis   string
}

type combinedOffer struct{ Seller, Price, URL, Terms string }

// Search results can omit the detail link. Their booking codes contain the HC
// property ID; only construct a reference when every available code agrees.
func combinedSearchDetailReference(name string, offers []combinedOffer, target string) string {
	u, err := url.Parse(target)
	if err != nil || u.Scheme != "https" || u.Host != "www.hotelscombined.com" || u.User != nil {
		return ""
	}
	path := combinedSearchPath.FindStringSubmatch(u.Path)
	if len(path) != 6 {
		return ""
	}
	id := ""
	for _, offer := range offers {
		link, err := url.Parse(offer.URL)
		if err != nil || link.Scheme != "https" || link.Host != "www.hotelscombined.com" || link.Path != "/book/hotel" {
			return ""
		}
		code := strings.Split(link.Query().Get("code"), ".")
		if len(code) != 5 || !combinedNumericID.MatchString(code[2]) || !combinedNumericID.MatchString(code[3]) {
			return ""
		}
		if id != "" && id != code[3] {
			return ""
		}
		id = code[3]
	}
	slug := strings.Trim(combinedSlugChars.ReplaceAllString(name, "-"), "-")
	if id == "" || slug == "" {
		return ""
	}
	return combinedDetailReference(fmt.Sprintf("https://www.hotelscombined.com/hotels/%s,%s-p%s-h%s-details/%s/%s/%sadults", slug, path[1], path[2], id, path[3], path[4], path[5]))
}

var (
	combinedCardStars        = regexp.MustCompile(`is a ([0-9]+) stars? property`)
	combinedCardNeighborhood = regexp.MustCompile(`located in the (.*?) neighborhood`)
	combinedCardRating       = regexp.MustCompile(`review score of ([0-9.]+) based on ([0-9,]+) reviews?`)
)

func combinedFreeCancellation(terms string) bool {
	terms = strings.Join(strings.Fields(strings.ToLower(terms)), " ")
	if !strings.Contains(terms, "free cancellation") {
		return false
	}
	for _, negative := range []string{"no free cancellation", "without free cancellation", "free cancellation not", "free cancellation is not", "non-refundable", "nonrefundable", "non refundable"} {
		if strings.Contains(terms, negative) {
			return false
		}
	}
	return true
}

// combinedParseRendered only accepts rates from the dated search results page.
func combinedParseRendered(data []combinedRendered, target string, req HotelRequest) []models.HotelResult {
	out := make([]models.HotelResult, 0, len(data))
	// Preserve the source's native filter parameter in the property reference.
	// This works for both stateless detail reads and cached detail IDs.
	scope, err := combinedFilters(req)
	if err != nil {
		return nil
	}
	if scope == "" {
		// A dated single-property refresh carries its filters in the URL.
		if u, err := url.Parse(target); err == nil {
			scope = u.Query().Get("fs")
		}
	}
	for _, row := range data {
		if row.Name == "" || !strings.HasPrefix(row.Price, "$") {
			continue
		}
		price, err := strconv.ParseFloat(strings.ReplaceAll(strings.TrimPrefix(row.Price, "$"), ",", ""), 64)
		if err != nil || price <= 0 {
			continue
		}
		basis := row.PriceBasis
		if basis == "" {
			basis = models.PriceBasisRoomNightly
		}
		nightly, total := models.NormalizeHotelPrice(price, basis, req.CheckIn, req.CheckOut)
		if nightly <= 0 {
			continue
		}
		derived := ""
		switch {
		case basis == models.PriceBasisRoomTotal:
			derived = "nightly_price"
		case total > 0:
			derived = "total_price"
		}
		bookingURL := target
		detailURL := combinedScopedReference(row.DetailURL, scope)
		if detailURL != "" {
			u, _ := url.Parse(detailURL)
			path := combinedDetailPath.FindStringSubmatch(u.Path)
			if req.CheckIn != "" && req.CheckIn != path[2] || req.CheckOut != "" && req.CheckOut != path[3] || req.Adults > 0 && strconv.Itoa(req.Adults) != path[4] {
				continue
			}
			bookingURL = detailURL
		}
		source := models.PriceSource{
			NightlyPrice: nightly, TotalPrice: total, PriceDerived: derived, PriceScope: "per_room",
			Provider: "hotelscombined", Seller: row.Seller, Price: price, Currency: "USD", Provenance: models.PriceLive, PriceBasis: basis, PriceConfidence: models.PriceConfidenceUnverified, BookingURL: bookingURL, CheckIn: req.CheckIn, CheckOut: req.CheckOut, RequestedCheckIn: req.CheckIn, RequestedCheckOut: req.CheckOut, Adults: &req.Adults, Rooms: &req.Rooms, Warnings: []string{"hotelscombined_fees_included_taxes_excluded"}, RetrievedAt: time.Now().UTC()}
		if strings.Contains(strings.ToLower(row.PriceTerms), "includes taxes") {
			source.Warnings = []string{"hotelscombined_price_marked_tax_inclusive"}
		}
		if combinedFreeCancellation(row.PriceTerms) {
			v := true
			source.Refundable = &v
			source.CancellationPolicy = "Free cancellation"
		}
		var refs []models.SourceRef
		if detailURL != "" {
			// Only an HC property link, validated above, establishes identity.
			u, _ := url.Parse(detailURL)
			id := combinedDetailPath.FindStringSubmatch(u.Path)[1]
			refs = []models.SourceRef{{Source: "hotelscombined", ID: id, Namespace: combinedHotelNamespace, URL: detailURL}}
			source.SourceRefs = refs
		}
		image := ""
		if len(row.Images) > 0 {
			image = row.Images[0]
		}
		sources := []models.PriceSource{source}
		for _, offer := range row.Offers {
			amount, err := strconv.ParseFloat(strings.ReplaceAll(strings.TrimPrefix(offer.Price, "$"), ",", ""), 64)
			if err != nil || amount <= 0 || !strings.HasPrefix(offer.Price, "$") {
				continue
			}
			quote := source
			quote.Seller, quote.Price, quote.BookingURL = offer.Seller, amount, offer.URL
			quote.PriceBasis, quote.PriceScope, quote.PriceDerived = "", "", ""
			quote.NightlyPrice, quote.TotalPrice = 0, 0
			quote.Warnings = []string{"hotelscombined_offer_price_basis_unverified"}
			quote.Refundable, quote.CancellationPolicy = nil, ""
			if combinedFreeCancellation(offer.Terms) {
				v := true
				quote.Refundable = &v
				quote.CancellationPolicy = "Free cancellation"
			}
			sources = append(sources, quote)
		}
		warnings := append([]string(nil), source.Warnings...)
		if basis == models.PriceBasisRoomTotal {
			warnings = append(warnings, "nightly_average_calculated_from_stay_total")
		}
		// A server-side filter is a request, not evidence on this card.
		detail := models.HotelSourceDetails{Source: "hotelscombined", ImageURLs: row.Images}
		if row.Rating > 0 {
			scale := 10.0
			detail.Rating, detail.RatingScale, detail.ReviewCount = &row.Rating, &scale, &row.ReviewCount
		}
		out = append(out, models.HotelResult{
			Name: row.Name, ImageURL: image, SourceRefs: refs, SourceDetails: []models.HotelSourceDetails{detail},
			Price: price, NightlyPrice: nightly, TotalPrice: total, PriceDerived: derived, PriceScope: "per_room",
			Currency: "USD", Rating: row.Rating, RatingScale: 10, ReviewCount: row.ReviewCount,
			Stars: row.Stars, Neighborhood: row.Neighborhood, UnverifiedAmenities: models.UnverifiedAmenities(nil, req.Amenities),
			BookingURL: bookingURL, PriceProvenance: models.PriceLive, PriceBasis: basis,
			PriceWarnings: warnings, PriceConfidence: models.PriceConfidenceUnverified, Sources: sources,
		})
		if req.Limit > 0 && len(out) >= req.Limit {
			break
		}
	}
	return out
}

func combinedSearchURL(ctx context.Context, req HotelRequest) (string, error) {
	in, e1 := time.Parse("2006-01-02", req.CheckIn)
	out, e2 := time.Parse("2006-01-02", req.CheckOut)
	if e1 != nil || e2 != nil || !out.After(in) {
		return "", errors.New("HotelsCombined requires valid check-in and check-out dates")
	}
	if req.Rooms != 1 || len(req.ChildrenAges) != 0 {
		return "", errors.New("HotelsCombined currently supports one room without children")
	}
	location := strings.TrimSpace(req.Location)
	if !combinedLocation.MatchString(location) {
		return "", errors.New("HotelsCombined requires an unambiguous ASCII city name")
	}
	u := "https://www.hotelscombined.com/mvm/smartyv2/search?where=" + url.QueryEscape(location)
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	r.Header.Set("User-Agent", "Mozilla/5.0")
	client := http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(r)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return "", fmt.Errorf("HotelsCombined destination lookup HTTP %d", res.StatusCode)
	}
	var destinations []combinedDestination
	if err = json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&destinations); err != nil {
		return "", err
	}
	var matches []combinedDestination
	for _, d := range destinations {
		if d.LocType == "city" && (strings.EqualFold(strings.TrimSpace(d.DisplayName), location) || (!strings.Contains(location, ",") && strings.EqualFold(strings.TrimSpace(strings.Split(d.DisplayName, ",")[0]), location))) {
			matches = append(matches, d)
		}
	}
	if len(matches) != 1 {
		return "", fmt.Errorf("HotelsCombined destination is ambiguous or unavailable: %s", location)
	}
	if _, err = strconv.Atoi(matches[0].ID); err != nil {
		return "", errors.New("invalid destination identifier")
	}
	slug := strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(matches[0].DisplayName), ", ", ","), " ", "-")
	return "https://www.hotelscombined.com/hotels/" + strings.ReplaceAll(url.PathEscape(slug+"-c"+matches[0].ID), "%2C", ",") + "/" + req.CheckIn + "/" + req.CheckOut + "/" + strconv.Itoa(req.Adults) + "adults", nil
}

func combinedPageLimit(requested int) int {
	if requested <= 0 {
		return 3
	}
	return min(requested, 5)
}

func searchHotelsCombined(ctx context.Context, req HotelRequest) ([]models.HotelResult, error) {
	if req.MaxPrice > 0 && req.Currency != "" && !strings.EqualFold(req.Currency, "USD") {
		rate, code := destinations.ConvertCurrency(ctx, 1, strings.ToUpper(req.Currency), "USD")
		if code == "USD" && rate > 0 {
			req.MinPrice *= rate
			req.MaxPrice *= rate
			req.Currency = "USD"
		} else {
			req.MinPrice, req.MaxPrice = 0, 0
		}
	}
	target, err := combinedSearchURL(ctx, req)
	if err != nil {
		return nil, err
	}
	target, err = combinedSearchOptions(target, req)
	if err != nil {
		return nil, err
	}
	reqPage := req
	reqPage.Limit = 0
	return combinedCollectPages(req, func(page int) combinedPage {
		return combinedFetchPage(ctx, target, page, reqPage)
	})
}

// Gottem holds one non-blocking lease per account. A parallel request would
// skip the renderer that is still serving the previous page.
func combinedCollectPages(req HotelRequest, fetch func(int) combinedPage) ([]models.HotelResult, error) {
	var rows []models.HotelResult
	var err error
	var more bool
	pages := combinedPageLimit(req.MaxPages)
	for page := 1; page <= pages; page++ {
		result := fetch(page)
		if result.err != nil {
			err = fmt.Errorf("HotelsCombined page %d: %w", page, result.err)
			break
		}
		rows = append(rows, result.rows...)
		more = combinedHasPage(result.body, page+1, false)
		if !more {
			break
		}
	}
	filtered := combinedFilterRows(rows, req)
	if err == nil && more && (req.Limit <= 0 || len(filtered) < req.Limit) {
		err = fmt.Errorf("HotelsCombined returned only the first %d pages", pages)
	}
	combinedCacheSearchRows(filtered, req)
	return filtered, err
}

func combinedFilterRows(rows []models.HotelResult, req HotelRequest) []models.HotelResult {
	scope, err := combinedFilters(req)
	if err != nil {
		return nil
	}
	filter, err := combinedParseOfferFilter(scope)
	if err != nil {
		return nil
	}
	filtered := make([]models.HotelResult, 0, len(rows))
	for _, row := range rows {
		if req.MinRating > 0 && (row.Rating == 0 || row.Rating < req.MinRating) {
			continue
		}
		// HC sometimes returns its usual headline alongside the requested
		// seller. Apply the same restrictions to discovery and cached quotes.
		if len(row.Sources) > 0 && (len(filter.sites) > 0 || filter.freeCancellation) {
			lead := row.Sources[0]
			row.Sources = filter.selectOffers(slices.Clone(row.Sources))
			if len(row.Sources) == 0 {
				continue
			}
			if !filter.accepts(lead.Seller, lead.Refundable != nil && *lead.Refundable) {
				// Alternative offer buttons do not establish a nightly unit.
				// Never inherit the rejected headline's price, taxes or basis.
				q := row.Sources[0]
				row.Price, row.Currency, row.PriceConfidence = q.Price, q.Currency, q.PriceConfidence
				row.NightlyPrice, row.TotalPrice, row.PriceDerived = q.NightlyPrice, q.TotalPrice, q.PriceDerived
				row.PriceBasis, row.PriceScope, row.PriceWarnings = q.PriceBasis, q.PriceScope, slices.Clone(q.Warnings)
				if row.PriceBasis == "" {
					row.PriceBasis = models.PriceBasisLeadIn
				}
			}
		}

		if !req.SeparateUnverified && (req.Currency == "" || strings.EqualFold(req.Currency, "USD")) {
			if row.NightlyPrice == 0 {
				basis := row.PriceBasis
				if basis == "" {
					basis = models.PriceBasisRoomNightly
				}
				row.NightlyPrice, _ = models.NormalizeHotelPrice(row.Price, basis, req.CheckIn, req.CheckOut)
			}
			nightly := row.NightlyPrice
			if row.PriceScope == "per_room" {
				nightly *= float64(max(1, req.Rooms))
			}
			if req.MinPrice > 0 && nightly < req.MinPrice || req.MaxPrice > 0 && (nightly <= 0 || nightly > req.MaxPrice) {
				continue
			}
		}
		filtered = append(filtered, row)
	}
	// Rank the entire fetched window before cutting to the requested count.
	// Missing counts stay last in both directions. HC has no verified local
	// recency/popularity field and its dated cards all cover the same nights.
	if key, order := sources.NormalizeHotelSort(req.Sort, req.SortOrder); key == "review_count" {
		slices.SortStableFunc(filtered, func(a, b models.HotelResult) int {
			if a.ReviewCount == 0 || b.ReviewCount == 0 || order == "desc" {
				return cmp.Compare(b.ReviewCount, a.ReviewCount)
			}
			return cmp.Compare(a.ReviewCount, b.ReviewCount)
		})
	}
	if req.Limit > 0 && len(filtered) > req.Limit {
		filtered = filtered[:req.Limit]
	}
	return filtered
}

func combinedHasPage(body string, page int, active bool) bool {
	doc, err := html.Parse(strings.NewReader(body))
	if err != nil {
		return false
	}
	want := "Page " + strconv.Itoa(page)
	var found bool
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "button" && combinedAttr(n, "aria-label") == want && (!active || combinedAttr(n, "aria-pressed") == "true") {
			found = true
		}
		for c := n.FirstChild; c != nil && !found; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return found
}

// Use only options verified against the site's own URL format.
func combinedSearchOptions(target string, req HotelRequest) (string, error) {
	u, err := url.Parse(target)
	if err != nil {
		return "", err
	}
	q := u.Query()
	order := sources.HotelOrderingFor("hotelscombined", req.Sort, req.SortOrder)
	switch order.Sort {
	case "recommended", "cheapest", "price", "nightly_price", "total_price", "rating", "stars", "distance", "newest", "popularity", "review_count", "nights_covered":
		// Unsupported reverse directions keep discovery order; only fetched
		// rows can then be ranked. Never reverse the first ascending page.
		q.Del("sort")
		if order.SourceOrder != "" {
			q.Set("sort", order.SourceOrder)
		}
	default:
		return "", fmt.Errorf("HotelsCombined sort %q is not supported", req.Sort)
	}
	scope, err := combinedFilters(req)
	if err != nil {
		return "", err
	}
	q.Del("fs")
	if scope != "" {
		q.Set("fs", scope)
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func combinedFilters(req HotelRequest) (string, error) {
	var filters []string
	if req.MinPrice < 0 || req.MaxPrice < 0 || req.MaxPrice > 0 && req.MinPrice > req.MaxPrice {
		return "", errors.New("invalid HotelsCombined price range")
	}
	if req.MaxPrice > 0 && (req.Currency == "" || strings.EqualFold(req.Currency, "USD")) && req.MaxPrice <= math.MaxInt32 {
		filters = append(filters, fmt.Sprintf("price=%d-%d", int(math.Floor(req.MinPrice)), int(math.Ceil(req.MaxPrice))))
	}
	if req.Stars != 0 {
		if req.Stars < 1 || req.Stars > 5 {
			return "", errors.New("HotelsCombined hotel class must be 1 to 5 stars")
		}
		if req.Stars >= 2 {
			filters = append(filters, "stars="+strconv.Itoa(req.Stars)+",5")
		}
	}
	if req.MinRating < 0 || req.MinRating > 10 {
		return "", errors.New("HotelsCombined rating must be between 0 and 10")
	}
	if req.MinRating >= 8 {
		filters = append(filters, "extendedrating=great")
	}
	var freebies []string
	if req.RefundableRequired {
		freebies = append(freebies, "freecancellation")
	}
	var amenities []string
	for _, amenity := range req.Amenities {
		if code := sources.HotelsCombinedFreebie(amenity); code != "" {
			if !slices.Contains(freebies, code) {
				freebies = append(freebies, code)
			}
		} else if code := sources.AmenityCode("hotelscombined", amenity); code != "" && !slices.Contains(amenities, code) {
			amenities = append(amenities, code)
		}
	}
	if len(freebies) > 0 {
		filters = append(filters, "freebies="+strings.Join(freebies, ","))
	}
	if len(amenities) > 0 {
		filters = append(filters, "amenities="+strings.Join(amenities, ","))
	}
	if req.PropertyType != "" && len(req.HotelsCombinedTypes) > 0 {
		return "", errors.New("choose either property_type or hotelscombined_types")
	}
	if req.PropertyType != "" {
		types := map[string]string{"hotel": "hotel", "apartment": "rental:apartment", "hostel": "hostel", "resort": "resort", "bnb": "bb", "villa": "rental:villa"}
		code, ok := types[strings.ToLower(strings.TrimSpace(req.PropertyType))]
		if !ok {
			return "", fmt.Errorf("HotelsCombined property type %q is not supported", req.PropertyType)
		}
		filters = append(filters, "property-type="+code)
	}
	if len(req.HotelsCombinedTypes) > 0 {
		types := map[string]string{"hotel": "hotel", "hostel": "hostel", "resort": "resort", "bed and breakfast": "bb", "guesthouse": "guesthouse", "apartment hotel": "apthotel", "inn": "inn", "motel": "motel", "apartment": "rental:apartment", "chalet": "rental:chalet", "condo": "rental:condo", "homestay": "rental:homestay", "house": "rental:holhome", "lodge": "rental:lodge", "studio": "rental:studio", "villa": "rental:villa", "campground": "rental:campgrnd", "capsule hotel": "capsulehotel", "holiday park": "rental:holpark", "houseboat": "rental:houseboat", "love hotel": "lovehotel"}
		var values []string
		for _, value := range req.HotelsCombinedTypes {
			code, ok := types[strings.ToLower(strings.TrimSpace(value))]
			if !ok {
				return "", fmt.Errorf("HotelsCombined property type %q is not supported", value)
			}
			values = append(values, code)
		}
		filters = append(filters, "property-type="+strings.Join(values, ","))
	}
	for _, group := range []struct {
		name   string
		values []string
		codes  map[string]string
	}{
		{"ambiance", req.HotelsCombinedStyles, map[string]string{"budget": "budget", "family": "familyfriendly", "golf": "golf", "luxury": "luxury", "romantic": "romantic", "spa": "spa_wellness", "trendy": "design"}},
		{"deals", req.HotelsCombinedDeals, map[string]string{"member rates": "memberrates", "private deals": "privatedeals"}},
	} {
		var values []string
		for _, value := range group.values {
			code, ok := group.codes[strings.ToLower(strings.TrimSpace(value))]
			if !ok {
				return "", fmt.Errorf("HotelsCombined %s filter %q is not supported", group.name, value)
			}
			values = append(values, code)
		}
		if len(values) > 0 {
			filters = append(filters, group.name+"="+strings.Join(values, ","))
		}
	}
	if len(req.HotelsCombinedSites) > 0 && len(req.HotelsCombinedExcludedSites) > 0 {
		return "", errors.New("choose either included or excluded HotelsCombined booking sites")
	}
	sites, prefix := req.HotelsCombinedSites, "~"
	if len(req.HotelsCombinedExcludedSites) > 0 {
		sites, prefix = req.HotelsCombinedExcludedSites, "-"
	}
	if len(sites) > 0 {
		for _, site := range sites {
			if !combinedSiteCode.MatchString(site) {
				return "", fmt.Errorf("invalid HotelsCombined booking site code %q", site)
			}
		}
		filters = append(filters, "providers="+prefix+strings.Join(sites, ","))
	}
	return strings.Join(filters, ";"), nil
}

func combinedFetchRendered(ctx context.Context, target, marker string) (string, error) {
	return combinedFetchWithRoutes(ctx, target, marker, os.Getenv("TRVL_HOTEL_RENDER_CONFIG"), "")
}

type combinedPage struct {
	body string
	rows []models.HotelResult
	err  error
}

func combinedFetchPage(ctx context.Context, target string, page int, req HotelRequest) combinedPage {
	config := os.Getenv("TRVL_HOTEL_RENDER_CONFIG")
	routeNames := os.Getenv("TRVL_HOTEL_RENDER_ROUTES")
	if page > 1 {
		routeNames = os.Getenv("TRVL_HOTEL_PAGINATION_ROUTES")
		if config != "" {
			config += ".page" + strconv.Itoa(page)
		}
	}
	routes := combinedRenderConfig("", routeNames).Routes
	if len(routes) == 0 {
		if page > 1 {
			return combinedPage{err: errors.New("HotelsCombined pagination routes are not configured")}
		}
		routes = []string{""}
	}
	return combinedSelectPage(ctx, page, routes, func(route string) combinedPage {
		body, err := combinedFetchWithRoutes(ctx, target, "primary-price", config, route)
		if err != nil {
			return combinedPage{err: err}
		}
		rows, err := combinedParseHTML(strings.NewReader(body), target, req)
		return combinedPage{body, rows, err}
	})
}

func combinedSelectPage(ctx context.Context, page int, routes []string, fetch func(string) combinedPage) combinedPage {
	var failures []error
	for _, route := range routes {
		if err := ctx.Err(); err != nil {
			return combinedPage{err: err}
		}
		result := fetch(route)
		if result.err == nil {
			if page == 1 || combinedHasPage(result.body, page, true) {
				return result
			}
			result.err = fmt.Errorf("page %d was not selected", page)
		}
		failures = append(failures, fmt.Errorf("%s: %w", route, result.err))
	}
	return combinedPage{err: errors.Join(failures...)}
}

func combinedFetchWithRoutes(ctx context.Context, target, marker, routeConfig, routeNames string) (string, error) {
	if routeConfig == "" {
		return "", errors.New("HotelsCombined rendered-page routes are not configured")
	}
	client, err := scraper.New(combinedRenderConfig(routeConfig, routeNames))
	if err != nil {
		return "", err
	}
	report, err := client.Fetch(ctx, scraper.Request{URL: target, Expect: "html", RequireJS: true, AllowSameOriginRedirect: true, RequiredMarkers: []string{marker}})
	if err != nil {
		return "", fmt.Errorf("HotelsCombined rendered-page fetch: %w", err)
	}
	if report.Content == nil {
		return "", errors.New("HotelsCombined returned no rendered page")
	}
	return *report.Content, nil
}

// An empty route list delegates route selection to Gottem's configured order.
func combinedRenderConfig(routeConfig, routeNames string) scraper.Config {
	var routes []string
	for _, route := range strings.Split(routeNames, ",") {
		if route = strings.TrimSpace(route); route != "" {
			routes = append(routes, route)
		}
	}
	return scraper.Config{RoutesConfig: routeConfig, Routes: routes, AllowedHosts: []string{"www.hotelscombined.com"}, EnvFrom: scraper.ProviderEnvironment(), MaxAttempts: len(routes), Timeout: 145 * time.Second}
}

// combinedParseHTML reads rendered search results, irrespective of the renderer.
func combinedParseHTML(r io.Reader, target string, req HotelRequest) ([]models.HotelResult, error) {
	doc, err := html.Parse(io.LimitReader(r, 8<<20))
	if err != nil {
		return nil, err
	}
	var currency, basis string
	var cards []*html.Node
	suggestions := false
	var visit func(*html.Node)
	visit = func(n *html.Node) {
		if n.Type == html.ElementNode {
			class := combinedAttr(n, "class")
			switch {
			case strings.Contains(class, "currency-code"):
				currency = strings.TrimSpace(combinedText(n))
			case strings.Contains(class, "resultInner") && !suggestions:
				cards = append(cards, n)
			}
		}
		if n.Type == html.TextNode && strings.Contains(n.Data, "Prices are based on 1 night, including fees but not including taxes") {
			basis = models.PriceBasisRoomNightly
		}
		if n.Type == html.TextNode && strings.Contains(n.Data, "Prices are based on the total cost of the stay, including fees but not including taxes") {
			basis = models.PriceBasisRoomTotal
		}
		if n.Type == html.TextNode && strings.Contains(n.Data, "Here are some other great options") {
			suggestions = true
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			visit(c)
		}
	}
	visit(doc)
	if currency != "USD" || basis == "" {
		return nil, errors.New("HotelsCombined price currency or basis could not be verified")
	}
	var data []combinedRendered
	for _, card := range cards {
		row := combinedRendered{PriceBasis: basis}
		if card.Parent != nil && combinedAttr(card.Parent, "role") == "group" {
			for child := card.Parent.FirstChild; child != nil; child = child.NextSibling {
				if strings.Contains(combinedAttr(child, "class"), "description") {
					facts := combinedText(child)
					if match := combinedCardStars.FindStringSubmatch(facts); len(match) == 2 {
						row.Stars, _ = strconv.Atoi(match[1])
					}
					if match := combinedCardNeighborhood.FindStringSubmatch(facts); len(match) == 2 {
						row.Neighborhood = match[1]
					}
					if match := combinedCardRating.FindStringSubmatch(facts); len(match) == 3 {
						row.Rating, _ = strconv.ParseFloat(match[1], 64)
						row.ReviewCount, _ = strconv.Atoi(strings.ReplaceAll(match[2], ",", ""))
					}
				}
			}
		}
		var walk func(*html.Node)
		walk = func(n *html.Node) {
			if n.Type == html.ElementNode {
				if n.Data == "a" && strings.HasPrefix(combinedAttr(n, "href"), "/book/hotel?") {
					href := combinedAttr(n, "href")
					parsed, err := url.Parse(href)
					if err == nil && parsed.Host == "" && parsed.Path == "/book/hotel" && parsed.RawQuery != "" {
						row.Offers = append(row.Offers, combinedOffer{Seller: combinedFindImageAlt(n, "provider-logo"), Price: combinedFindText(n, "Ptt7-price"), URL: "https://www.hotelscombined.com" + href, Terms: combinedText(n)})
					}
					return
				}
				if n.Data == "img" && len(row.Images) < 10 {
					if photo := combinedPhotoURL(combinedAttr(n, "src")); photo != "" {
						row.Images = append(row.Images, photo)
					}
				}
				class := combinedAttr(n, "class")
				if strings.Contains(class, "big-name") && row.Name == "" {
					row.Name = strings.TrimSpace(combinedText(n))
					if n.Data == "a" {
						row.DetailURL = combinedDetailReference(combinedAttr(n, "href"))
					}
				}
				if strings.Contains(class, "priceSection") {
					row.Price = combinedFindText(n, "primary-price")
					row.Seller = combinedFindImageAlt(n, "price-provider")
					row.PriceTerms = combinedText(n)
					return
				}
			}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				walk(c)
			}
		}
		walk(card)
		if row.DetailURL == "" {
			row.DetailURL = combinedSearchDetailReference(row.Name, row.Offers, target)
		}
		data = append(data, row)
	}
	rows := combinedParseRendered(data, target, req)
	if len(rows) == 0 {
		return nil, errors.New("HotelsCombined returned no parseable dated prices")
	}
	return rows, nil
}
func combinedAttr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}
func combinedText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(x *html.Node) {
		if x.Type == html.TextNode {
			if text := strings.TrimSpace(x.Data); text != "" {
				if b.Len() > 0 {
					b.WriteByte(' ')
				}
				b.WriteString(text)
			}
		}
		for c := x.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}
func combinedFindText(n *html.Node, cls string) string {
	if strings.Contains(combinedAttr(n, "class"), cls) {
		return strings.TrimSpace(combinedText(n))
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if s := combinedFindText(c, cls); s != "" {
			return s
		}
	}
	return ""
}
func combinedFindImageAlt(n *html.Node, cls string) string {
	if strings.Contains(combinedAttr(n, "class"), cls) {
		var walk func(*html.Node) string
		walk = func(x *html.Node) string {
			if x.Data == "img" {
				return combinedAttr(x, "alt")
			}
			for c := x.FirstChild; c != nil; c = c.NextSibling {
				if s := walk(c); s != "" {
					return s
				}
			}
			return ""
		}
		return walk(n)
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if s := combinedFindImageAlt(c, cls); s != "" {
			return s
		}
	}
	return ""
}
