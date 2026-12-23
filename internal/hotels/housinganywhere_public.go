package hotels

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

// Use the public unit ID, not the result row ID (a different number).
var haUnitLink = regexp.MustCompile(`^https://housinganywhere\.com/room/(ut[1-9][0-9]*)/[a-z]{2}/[\p{L}0-9_-]+/[\p{L}0-9_-]+/?$`)
var haEscapedASCII = regexp.MustCompile(`%[0-7]`)
var haUnitCurrency = regexp.MustCompile(`^[A-Z]{3}$`)

// HousingAnywhereListingID accepts only direct unit links from the public search.
func HousingAnywhereListingID(raw string) string {
	// url.URL.String percent-encodes non-ASCII city names. Allow UTF-8
	// letters once, never encoded separators, ASCII or a second encoding.
	if strings.Contains(raw, "%") {
		decoded, err := url.PathUnescape(raw)
		if err != nil || haEscapedASCII.MatchString(raw) {
			return ""
		}
		raw = decoded
	}
	if m := haUnitLink.FindStringSubmatch(raw); m != nil {
		return m[1]
	}
	return ""
}

type haUnit struct {
	algoliaHit
	RecordType            string
	UnitTypeInternalID    int
	ListingPath           string
	Street                string
	PreviewImage          string
	FreePlaces            int
	MinimalRentalPeriod   int
	BookableDateFromStart string
	TotalSize             string `json:"facility_total_size"`
	BedroomSize           string `json:"facility_bedroom_size"`
	BedroomCount          string `json:"facility_bedroom_count"`
	StudentHousing        string `json:"facility_student_housing"`
	PriceType             string
	PricingValues         struct {
		Flat    float64
		Monthly map[string]float64
	}
}

type haCityPage struct {
	CityInfo struct{ City, Country string }
	Filters  struct {
		StartDate, EndDate, Sorting                     string
		FlexDays                                        *int
		Categories, Amenities, Facilities, BedroomCount []string
	}
	PageInfo struct{ Offset, Total, Pages int }
	Listings []haUnit
}

// The public URL requires a country. For bare city names reuse trvl's own
// city map, without a geocoding request or guessing a market from search hits.
func haCityURL(city, country string) (string, string, error) {
	if country == "" {
		for _, code := range models.ResolveCityToAirports(city) {
			if c := models.CountryNames[models.AirportCountry(code)]; c != "" {
				if country != "" && country != c {
					return "", "", fmt.Errorf("housinganywhere: specify the country for %s", city)
				}
				country = c
			}
		}
		if country == "" {
			country = models.CountryNames[strings.ToUpper(bluegroundMarkets[bluegroundToken(city)].country)]
		}
	} else if name := models.CountryNames[strings.ToUpper(bluegroundCountries[bluegroundToken(country)])]; name != "" {
		country = name
	}
	if country == "" {
		return "", "", fmt.Errorf("housinganywhere: specify city and country")
	}
	slug := strings.ReplaceAll(city+"--"+country, " ", "-")
	return haListingBase + "/s/" + url.PathEscape(slug), country, nil
}

func haDatedSort(sort string) string {
	switch haIndexForSort(sort) {
	case "production_listings_price_low_to_high":
		return "lowToHigh"
	case "production_listings_price_high_to_low":
		return "highToLow"
	case "production_listings_most_recent":
		return "mostRecent"
	}
	return ""
}

// Parse the quoted JSON as data, without executing the script. The route
// number changes between site builds, so identify the search loader by shape.
func haDecodeCityPage(body []byte) (*haCityPage, error) {
	_, src, ok := bytes.Cut(body, []byte("window.__staticRouterHydrationData = JSON.parse("))
	var payload string
	var state struct{ LoaderData map[string]*haCityPage }
	if !ok || json.NewDecoder(bytes.NewReader(src)).Decode(&payload) != nil || json.Unmarshal([]byte(payload), &state) != nil {
		return nil, fmt.Errorf("housinganywhere: missing or invalid search data")
	}
	for _, p := range state.LoaderData {
		if p != nil && p.Listings != nil && p.CityInfo.City != "" {
			return p, nil
		}
	}
	return nil, fmt.Errorf("housinganywhere: missing city listings")
}

func haDatedSearch(ctx context.Context, city, country string, opts HotelSearchOptions) ([]models.HotelResult, error) {
	ci, co, ok := stayDates(opts)
	if !ok {
		return nil, fmt.Errorf("housinganywhere: invalid rental dates")
	}
	base, country, err := haCityURL(city, country)
	if err != nil {
		return nil, err
	}
	// Otherwise HousingAnywhere expands both ends of the stay by two weeks.
	q := url.Values{"startDate": {opts.CheckIn}, "endDate": {opts.CheckOut}, "flexDays": {"0"}, "currency": {"USD"}}
	if lo, hi, ok := nativeBudget(ctx, opts, "USD", 3000); ok {
		q.Set("priceMin", strconv.Itoa(lo))
		q.Set("priceMax", strconv.Itoa(hi))
	}
	order := haDatedSort(nativeHotelOrder(opts))
	if order != "" {
		q.Set("sorting", order)
	}
	haSearchFilters(q, opts)
	limit := min(max(opts.MaxPages, 1), maxPages)
	seen := map[string]bool{}
	var result []models.HotelResult
	for i := 0; i < limit; i++ {
		if i > 0 {
			q.Set("page", strconv.Itoa(i+1))
		}
		body, err := haGet(ctx, base+"?"+q.Encode(), "text/html")
		var p *haCityPage
		if err == nil {
			p, err = haDecodeCityPage(body)
		}
		if err == nil && (!haHitMatchesRequestedDestination(p.CityInfo.City, p.CityInfo.Country, city, country) ||
			p.Filters.StartDate != opts.CheckIn || p.Filters.EndDate != opts.CheckOut ||
			p.Filters.FlexDays == nil || *p.Filters.FlexDays != 0 || order != "" && p.Filters.Sorting != order || !haAppliedFilters(p, q)) {
			err = fmt.Errorf("housinganywhere: search did not honor the requested destination, dates, filters or sort order")
		}
		if err != nil {
			if i == 0 {
				return nil, err
			}
			opts.markLimited("page_failed")
			break
		}
		if p.PageInfo.Offset != i {
			opts.markLimited("page_mismatch")
			break
		}
		before := len(seen)
		for _, unit := range p.Listings {
			if seen[unit.ListingPath] {
				continue
			}
			seen[unit.ListingPath] = true
			if unit.RecordType != "unit-type" || unit.FreePlaces < max(opts.Guests, 1) ||
				!haHitMatchesRequestedDestination(unit.City, unit.Country, city, country) || !haUnitMatches(unit, opts) {
				continue
			}
			if h, ok := unit.rental(ci, co); ok {
				result = append(result, h)
			} else {
				opts.markLimited("unpriced_or_unmatched_dates")
			}
		}
		if i > 0 && before == len(seen) && len(p.Listings) > 0 {
			opts.markLimited("repeated_page")
			break
		}
		if len(seen) >= p.PageInfo.Total {
			break
		}
		if len(p.Listings) == 0 || i+1 >= p.PageInfo.Pages || i+1 >= limit {
			opts.markLimited("page_limit")
			break
		}
	}
	// The site sorts by minimum rent. Rank the selected month's prices
	// across all fetched pages before the caller applies its display limit.
	switch order {
	case "lowToHigh":
		sortHotels(result, "price", 0, 0)
	case "highToLow":
		sortHotels(result, "expensive", 0, 0)
	}
	return result, nil
}

func (u haUnit) rental(ci, co time.Time) (models.HotelResult, bool) {
	link := haListingURL(u.ListingPath)
	id := HousingAnywhereListingID(link)
	if id == "" || id != "ut"+strconv.Itoa(u.UnitTypeInternalID) || !haUnitCurrency.MatchString(u.Currency) ||
		u.MaximumStay > 0 && co.After(addCalendarMonths(ci, u.MaximumStay)) {
		return models.HotelResult{}, false
	}
	if from, err := time.Parse(time.RFC3339, u.BookableDateFromStart); err == nil && !from.IsZero() {
		if from.After(ci) {
			return models.HotelResult{}, false
		}
		u.DateFrom = from.Format(time.DateOnly)
	}

	// pricingValues contains whole display units. The raw price is cents
	// and can be a placeholder (even 1 EUR) for seasonal rents.
	var price float64
	switch u.PriceType {
	case "flat":
		price = u.PricingValues.Flat
	case "monthly":
		price = u.PricingValues.Monthly[ci.Format("m-01")]
	}
	if price <= 0 {
		return models.HotelResult{}, false
	}
	size := u.TotalSize
	if strings.HasSuffix(u.PropertyType, "_ROOM") {
		size = u.BedroomSize
	}
	u.PropertySize, _ = strconv.ParseFloat(size, 64)
	u.PropertyType = strings.ToLower(strings.ReplaceAll(u.PropertyType, "_", " "))
	u.MinimumStayMonths = u.MinimalRentalPeriod
	h := models.HotelResult{
		HotelID: id, Name: haDisplayName(u.algoliaHit), Address: haAddress(u.algoliaHit),
		Description: haDescription(u.algoliaHit), PropertyType: u.PropertyType,
		BookingURL: link, Lat: u.Geoloc.Lat, Lon: u.Geoloc.Lng, MinStayMonths: u.MinimumStayMonths,
		Price: price, Currency: u.Currency, PriceBasis: models.PriceBasisMonthly,
		Sources: []models.PriceSource{{Provider: "housinganywhere", BookingURL: link,
			Price: price, Currency: u.Currency, PriceBasis: models.PriceBasisMonthly}},
	}
	if u.Street != "" {
		h.Address = u.Street + ", " + h.Address
	}
	if strings.HasPrefix(u.PreviewImage, "https://housinganywhere.imgix.net/") {
		h.ImageURL = u.PreviewImage
	}
	if u.PriceType == "monthly" {
		h.PriceWarnings = []string{models.PriceWarningFirstMonthRent}
	}
	facts := map[string]any{"capacity": u.FreePlaces, "minimum_stay_months": u.MinimalRentalPeriod}
	if bedrooms, err := strconv.Atoi(u.BedroomCount); err == nil && bedrooms >= 0 {
		facts["bedrooms"] = bedrooms
	}
	if u.StudentHousing == "yes" || u.StudentHousing == "no" {
		// The source calls this student housing, not a tenant eligibility check.
		facts["student_housing"] = u.StudentHousing == "yes"
	}
	raw, _ := json.Marshal(facts)
	h.SourceDetails = []models.HotelSourceDetails{{Source: "housinganywhere", Details: raw}}
	return h, true
}

func haSearchFilters(q url.Values, opts HotelSearchOptions) {
	switch opts.RoomType {
	case "entire_home":
		q.Set("categories", "apartment-for-rent,studio-for-rent")
	case "private_room":
		q.Set("categories", "private-rooms")
	case "shared_room":
		q.Set("categories", "shared-rooms")
	}
	if opts.MinBedrooms > 0 {
		var values []string
		for n := min(opts.MinBedrooms, 4); n < 4; n++ {
			values = append(values, strconv.Itoa(n))
		}
		q.Set("bedroomCount", strings.Join(append(values, "4+"), ","))
	}
	for _, code := range sources.AmenityValues("housinganywhere", opts.Amenities) {
		family, value, ok := strings.Cut(code, ":")
		if ok {
			if previous := q.Get(family); previous != "" {
				value = previous + "," + value
			}
			q.Set(family, value)
		}
	}
}

func haAppliedFilters(p *haCityPage, q url.Values) bool {
	for key, actual := range map[string][]string{
		"categories": p.Filters.Categories, "amenities": p.Filters.Amenities,
		"facilities": p.Filters.Facilities, "bedroomCount": p.Filters.BedroomCount,
	} {
		if requested := q.Get(key); requested != "" {
			for _, value := range strings.Split(requested, ",") {
				if !slices.Contains(actual, value) {
					return false
				}
			}
		}
	}
	return true
}

func haUnitMatches(u haUnit, opts HotelSearchOptions) bool {
	switch opts.RoomType {
	case "entire_home":
		if u.PropertyType != "APARTMENT" && u.PropertyType != "STUDIO" {
			return false
		}
	case "private_room":
		if u.PropertyType != "PRIVATE_ROOM" {
			return false
		}
	case "shared_room":
		if u.PropertyType != "SHARED_ROOM" {
			return false
		}
	}
	if opts.MinBedrooms > 0 {
		if bedrooms, err := strconv.Atoi(u.BedroomCount); err == nil && bedrooms < opts.MinBedrooms {
			return false
		}
	}
	return true
}
