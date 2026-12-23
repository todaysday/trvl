package hotels

// Flatio publishes a server-rendered city catalogue. Dated pages contain
// stay totals, while undated pages advertise a sample month or a legacy
// nightly rate. The property page is fetched only by get_details.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"

	"bytes"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/providers"
	"github.com/MikkoParkkola/trvl/internal/sources"
	"golang.org/x/time/rate"
)

// flatioEnabled controls whether SearchFlatio makes live HTTP requests. Disabled
// in the test suite (see testmain_test.go).
var flatioEnabled = true

// flatioBaseURL is the root of the Flatio site. Overridable in tests.
var flatioBaseURL = "https://www.flatio.com"

const flatioUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) " +
	"AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"

var flatioLimiter = rate.NewLimiter(rate.Every(500*time.Millisecond), 2)

// Use the standard transport, including its environment proxy. The client
// never changes after initialization. Tests can supply a separate fetcher.
var flatioClient providers.Fetcher
var flatioHTTP = &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
	if len(via) > 1 || req.URL.User != nil {
		return http.ErrUseLastResponse
	}
	return validateDestinationResponseURL(via[0].URL, req.URL)
}}

func flatioFetcher() providers.Fetcher {
	if flatioClient != nil {
		return flatioClient
	}
	return flatioHTTP
}

// flatioLDJSONRe extracts each schema.org JSON-LD block from the SSR HTML.
var flatioLDJSONRe = regexp.MustCompile(
	`(?s)<script[^>]*type="application/ld\+json"[^>]*>\s*(\{.*?\})\s*</script>`)

var flatioNextPage = regexp.MustCompile(`(?i)<link\s+rel="next"\s+href=`)

// flatioLDDoc models the subset of the JSON-LD graph we consume.
type flatioLDDoc struct {
	Graph []flatioLDNode `json:"@graph"`
}

type flatioLDNode struct {
	Type        string            `json:"@type"`
	ItemListEle []json.RawMessage `json:"itemListElement"`
}

type flatioLDListItem struct {
	Item flatioLDItem `json:"item"`
}

type flatioLDItem struct {
	Name    string         `json:"name"`
	URL     string         `json:"url"`
	Image   string         `json:"image"`
	Offers  flatioLDOffers `json:"offers"`
	Address struct {
		City    string `json:"addressLocality"`
		Country string `json:"addressCountry"`
	} `json:"address"`
	Rating struct {
		Value json.Number `json:"ratingValue"`
		Count int         `json:"ratingCount"`
		Best  float64     `json:"bestRating"`
	} `json:"aggregateRating"`
}

type flatioLDOffers struct {
	Price         json.Number `json:"price"`
	PriceCurrency string      `json:"priceCurrency"`
	Availability  string      `json:"availability"`
	AvailableFrom string      `json:"availabilityStarts"`
	URL           string      `json:"url"`
	// PriceSpecification is kept raw: schema.org allows an object or an array,
	// and a shape change here must not break the whole parse.
	PriceSpecification json.RawMessage `json:"priceSpecification"`
}

type flatioQuantity struct {
	Value    int    `json:"value"`
	UnitCode string `json:"unitCode"`
	UnitText string `json:"unitText"`
}

type flatioLDPriceSpec struct {
	Type      string         `json:"@type"`
	Name      string         `json:"name"`
	Price     json.Number    `json:"price"`
	Currency  string         `json:"priceCurrency"`
	PriceType string         `json:"priceType"`
	Reference flatioQuantity `json:"referenceQuantity"`
	Eligible  flatioQuantity `json:"eligibleQuantity"`
	ValidFrom string         `json:"validFrom"`
}

// A dated card can show both an average for 30 days and a larger total.
// Only a matching total covers the actual lease. Shorter stays display the
// total directly and count inclusive calendar days in referenceQuantity.
func (o flatioLDOffers) quote(opts HotelSearchOptions) (float64, string) {
	price, err := o.Price.Float64()
	if err != nil || price <= 0 {
		return 0, ""
	}
	ci, co, dated := stayDates(opts)
	if len(o.PriceSpecification) == 0 && !dated {
		return price, models.PriceBasisRoomNightly
	}
	var specs []flatioLDPriceSpec
	if json.Unmarshal(o.PriceSpecification, &specs) != nil {
		var one flatioLDPriceSpec
		if json.Unmarshal(o.PriceSpecification, &one) != nil {
			return 0, ""
		}
		specs = []flatioLDPriceSpec{one}
	}
	nights := int(co.Sub(ci).Hours() / 24)
	basis := models.PriceBasisRoomTotal
	if dated && allowsMonthly(opts) && co.Equal(addCalendarMonths(ci, 1)) {
		basis = models.PriceBasisMonthly
	}
	for _, sp := range specs {
		if sp.PriceType != "" || sp.Currency != "" && !strings.EqualFold(o.PriceCurrency, sp.Currency) {
			continue
		}
		amount, err := sp.Price.Float64()
		if dated && sp.Type == "CompoundPriceSpecification" && sp.Name == "total" {
			q := sp.Eligible
			if err == nil && amount > 0 && q.Value == nights && q.UnitCode == "DAY" && q.UnitText == "night" {
				return amount, basis
			}
			continue
		}
		if sp.Price != "" && (err != nil || amount != price) {
			continue
		}
		q := sp.Reference
		if dated {
			if nights < 30 && sp.ValidFrom == "" && q.UnitCode == "DAY" && q.Value == nights+1 {
				return price, basis
			}
			continue
		}
		if q.UnitCode == "MON" && q.Value == 1 || q.UnitCode == "DAY" && q.Value >= 28 && q.Value <= 31 {
			return price, models.PriceBasisMonthly
		}
		if q.UnitCode == "DAY" && q.Value == 1 {
			return price, models.PriceBasisRoomNightly
		}
	}
	return 0, ""
}

func flatioParams(opts HotelSearchOptions) url.Values {
	q := url.Values{}
	if _, _, ok := stayDates(opts); ok {
		q.Set("f[from]", opts.CheckIn)
		q.Set("f[to]", opts.CheckOut)
	}
	if n := opts.Guests; n > 0 {
		q.Set("f[person]", strconv.Itoa(n))
	}
	if order := sources.HotelOrderingFor("flatio", opts.Sort, opts.SortOrder).SourceOrder; order != "" {
		q.Set("f[order]", order)
	}
	if opts.RoomType == "private_room" {
		q.Set("f[singleRoom]", "1")
	} else if opts.PropertyType == "apartment" || opts.RoomType == "entire_home" {
		q.Set("f[fullApartment]", "1")
	}
	if opts.MinBedrooms > 0 {
		q.Set("f[bedrooms]", strconv.Itoa(opts.MinBedrooms))
	}
	if opts.InstantBook {
		q.Set("f[instantBooking]", "1")
	}
	if opts.Pets > 0 {
		q.Set("f[animals]", "1")
	}
	return q
}

// The public route redirects reordered parameters and discards currency.
// Match its own next-page links to avoid extra requests. Prices always
// carry the currency actually published by Flatio.
func flatioQuery(params url.Values) string {
	var parts []string
	for _, key := range []string{"f[fullApartment]", "f[singleRoom]", "f[person]", "f[from]", "f[to]", "f[bedrooms]", "f[animals]", "f[order]", "f[instantBooking]", "f[priceFrom]", "f[priceTo]", "page"} {
		if v := params.Get(key); v != "" {
			parts = append(parts, url.QueryEscape(key)+"="+url.QueryEscape(v))
		}
	}
	return strings.Join(parts, "&")
}

// SearchFlatio requests one rental period per search. A shorter monthly
// comparison uses the same proposed checkout as the other rental providers.
func SearchFlatio(ctx context.Context, location string, opts HotelSearchOptions) ([]models.HotelResult, error) {
	if !flatioEnabled {
		return nil, nil
	}
	if _, _, ok := stayDates(opts); !ok && (opts.CheckIn != "" || opts.CheckOut != "") {
		return nil, fmt.Errorf("flatio: invalid stay dates")
	}
	city := flatioLocationToken(location)
	if city == "" || city == "." || city == ".." || strings.ContainsAny(city, "/\\") {
		return nil, fmt.Errorf("flatio: a city is required")
	}
	if allowsMonthly(opts) {
		if end := MonthlyComparisonCheckOut(opts.CheckIn, opts.CheckOut); end != "" {
			opts.CheckOut = end
		}
	}
	var country string
	if i := strings.LastIndex(location, ","); i >= 0 {
		country = bluegroundCountries[bluegroundToken(location[i+1:])]
	}
	params := flatioParams(opts)
	cityName, countryName := haDestinationFromLocation(location)
	if strings.EqualFold(cityName, "Berlin") && (countryName == "" || haCountryMatchKey(countryName) == "de") {
		if lo, hi, ok := nativeBudget(ctx, opts, "EUR", 1); ok {
			params.Set("f[priceFrom]", strconv.Itoa(lo))
			params.Set("f[priceTo]", strconv.Itoa(hi))
		}
	}
	limit := min(max(opts.MaxPages, 1), maxPages)
	var results []models.HotelResult
	seen := make(map[string]bool)
	for page := 1; page <= limit; page++ {
		if page > 1 {
			params.Set("page", strconv.Itoa(page))
		}
		body, err := flatioGet(ctx, flatioBaseURL+"/s/"+url.PathEscape(city)+"?"+flatioQuery(params))
		var rows []models.HotelResult
		if err == nil {
			rows, err = parseFlatioHTML(body, opts, country)
		}
		if err != nil {
			if len(results) == 0 {
				return nil, fmt.Errorf("flatio: %w", err)
			}
			opts.markLimited("page_failed")
			break
		}
		before := len(results)
		for _, h := range rows {
			if !seen[h.HotelID] {
				seen[h.HotelID] = true
				results = append(results, h)
			}
		}
		if page > 1 && len(results) == before {
			opts.markLimited("page_repeated")
			break
		}
		if !flatioNextPage.Match(body) {
			break
		}
		if page == limit {
			opts.markLimited("page_limit")
		}
	}
	if opts.Sort == "rating" && opts.SortOrder == "asc" {
		sortHotelSearch(results, opts)
	} else {
		sortHotels(results, nativeHotelOrder(opts), opts.CenterLat, opts.CenterLon)
	}
	return results, nil
}

// flatioLocationToken converts a free-text location to the Title_Case
// underscore-joined city token Flatio's /s/ route uses: "lisbon" -> "Lisbon",
// "abu dhabi, uae" -> "Abu_Dhabi".
func flatioLocationToken(location string) string {
	city := location
	if i := strings.IndexByte(location, ','); i >= 0 {
		city = location[:i]
	}
	city = strings.TrimSpace(city)
	if city == "" {
		return ""
	}
	fields := strings.Fields(city)
	for i, w := range fields {
		runes := []rune(strings.ToLower(w))
		if len(runes) > 0 {
			runes[0] = []rune(strings.ToUpper(string(runes[0])))[0]
		}
		fields[i] = string(runes)
	}
	return strings.Join(fields, "_")
}

func flatioGet(ctx context.Context, rawURL string) ([]byte, error) {
	if err := flatioLimiter.Wait(ctx); err != nil {
		return nil, fmt.Errorf("rate limiter: %w", err)
	}
	f := flatioFetcher()
	if f == nil {
		return nil, fmt.Errorf("no fetcher available")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	resp, err := f.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("unexpected status %d for %s", resp.StatusCode, rawURL)
	}
	var effectiveURL *url.URL
	if resp.Request != nil {
		effectiveURL = resp.Request.URL
	}
	if err := validateDestinationResponseURL(req.URL, effectiveURL); err != nil {
		return nil, err
	}
	return io.ReadAll(io.LimitReader(resp.Body, 16<<20))
}

// Reject a city fallback that silently ignored the selected dates. Parse
// the items individually so one broken card does not erase the whole page.
func parseFlatioHTML(html []byte, opts HotelSearchOptions, country string) ([]models.HotelResult, error) {
	if _, _, ok := stayDates(opts); ok {
		echo := `&quot;checkIn&quot;:&quot;` + opts.CheckIn + `&quot;,&quot;checkOut&quot;:&quot;` + opts.CheckOut + `&quot;`
		if !bytes.Contains(html, []byte(echo)) {
			return nil, fmt.Errorf("search page did not confirm dates")
		}
	}
	var results []models.HotelResult
	foundList := false
	dropped := false
	for _, m := range flatioLDJSONRe.FindAllSubmatch(html, -1) {
		var doc flatioLDDoc
		if err := json.Unmarshal(m[1], &doc); err != nil {
			continue
		}
		for _, node := range doc.Graph {
			if node.Type != "ItemList" {
				continue
			}
			foundList = true
			for _, raw := range node.ItemListEle {
				var li flatioLDListItem
				if json.Unmarshal(raw, &li) == nil {
					if country != "" && !strings.EqualFold(li.Item.Address.Country, country) {
						continue
					}
					if h, ok := flatioItemToHotel(li.Item, opts); ok {
						results = append(results, h)
						continue
					}
				}
				dropped = true
			}
		}
	}
	if !foundList {
		return nil, fmt.Errorf("no ItemList in ld+json")
	}
	if dropped {
		if len(results) == 0 {
			return nil, fmt.Errorf("no usable listing prices for this period")
		}
		opts.markLimited("unpriced_or_unmatched_dates")
	}
	return results, nil
}

func flatioItemToHotel(item flatioLDItem, opts HotelSearchOptions) (models.HotelResult, bool) {
	link := strings.TrimSpace(item.URL)
	if link == "" {
		link = strings.TrimSpace(item.Offers.URL)
	}
	id := RentalListingKey(models.SourceRef{Source: "flatio", URL: link})
	if target := strings.TrimSpace(item.Offers.URL); target != "" && target != link {
		return models.HotelResult{}, false
	}
	if state := item.Offers.Availability; state != "" && state != "https://schema.org/InStock" && state != "InStock" {
		return models.HotelResult{}, false
	}
	if opts.CheckIn != "" && item.Offers.AvailableFrom > opts.CheckIn {
		return models.HotelResult{}, false
	}
	price, basis := item.Offers.quote(opts)
	currency := strings.ToUpper(strings.TrimSpace(item.Offers.PriceCurrency))
	if id == "" || price <= 0 || len(currency) != 3 {
		return models.HotelResult{}, false
	}
	kind := "apartment"
	if strings.Contains(link, "/rent/room/") {
		kind = "room"
	} else if strings.Contains(link, "/rent/house/") {
		kind = "house"
	}
	name := strings.TrimSpace(item.Name)
	if name == "" {
		name = "Flatio " + kind + " " + id
	}
	h := models.HotelResult{
		Name: name, HotelID: id, Price: price, Currency: currency, BookingURL: link,
		Address:    strings.Trim(strings.Join([]string{item.Address.City, item.Address.Country}, ", "), ", "),
		PriceBasis: basis, PropertyType: kind, ImageURL: strings.TrimSpace(item.Image),
		Sources: []models.PriceSource{{Provider: "flatio", Price: price, PriceBasis: basis, Currency: currency, BookingURL: link}},
	}
	if rating, err := item.Rating.Value.Float64(); err == nil && rating > 0 && rating <= 5 && item.Rating.Best == 5 {
		h.Rating, h.RatingScale, h.ReviewCount = rating, 5, item.Rating.Count
	}
	if basis == models.PriceBasisRoomTotal {
		h.TotalPrice = price
		h.Sources[0].TotalPrice = price
	} else if basis == models.PriceBasisMonthly && opts.CheckIn == "" {
		h.Sources[0].Warnings = []string{"sample_month_only"}
	}
	return h, true
}
