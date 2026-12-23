package hotels

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/mcpbridge"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

// Contracts: https://www.hellolanding.com/api/public/tools.json and /llms.txt.
// The public GET /search mirror supports fewer controls; only the advertised
// MCP search_apartments_tool accepts native sort and the complete filter set.
type landingPublicCity struct {
	Slug, Name, State string
}

type landingPublicPage struct {
	DisplayCity landingPublicCity   `json:"display_city"`
	Page        int                 `json:"page"`
	TotalPages  int                 `json:"total_pages"`
	TotalCount  int                 `json:"total_count"`
	Homes       []landingPublicHome `json:"homes"`
}

type landingPublicHome struct {
	landingHome
	HomeURL             string `json:"home_url"`
	HeroImageURL        string `json:"hero_image_url"`
	City, State         string
	Bedrooms            *int     `json:"bedrooms"`
	Bathrooms           *float64 `json:"bathrooms"`
	SquareFeet          int      `json:"square_feet"`
	Latitude, Longitude float64
	IsPriceMonthly      *bool  `json:"is_price_monthly"`
	PriceNote           string `json:"price_note"`
	Property            struct {
		MemberRating struct {
			Average *float64 `json:"average"`
			Count   *int     `json:"count"`
		} `json:"member_rating"`
	} `json:"property"`
}

func landingPublicSearch(ctx context.Context, location string, opts HotelSearchOptions) ([]models.HotelResult, error) {
	if opts.RoomType == "private_room" || opts.RoomType == "shared_room" {
		return nil, fmt.Errorf("landing supplies entire apartments: %w", models.ErrNotApplicable)
	}
	if opts.CheckIn != "" || opts.CheckOut != "" {
		if _, _, valid := stayDates(opts); !valid {
			return nil, fmt.Errorf("landing: invalid rental dates")
		}
	}
	city, err := landingPublicDestination(ctx, location)
	if err != nil {
		return nil, err
	}
	args := map[string]any{
		"scope": map[string]any{"display_city": city.Slug},
		"page":  1, "per_page": 25, "include_hero_images": false,
	}
	if opts.CheckIn != "" {
		args["start_date"], args["end_date"] = opts.CheckIn, opts.CheckOut
	}
	if opts.MinBedrooms > 0 {
		args["min_bedrooms"] = opts.MinBedrooms
	}
	if opts.MinBathrooms > 0 {
		args["min_bathrooms"] = min(opts.MinBathrooms, 3)
	}
	if opts.Currency != "" && opts.Currency != "USD" && opts.MaxPrice > 0 {
		lo, hi, ok := nativeBudget(ctx, opts, "USD", 1)
		if ok {
			args["price_unit"], args["min_price"], args["max_price"] = "per_night", lo, hi
		}
	} else if opts.MinPrice > 0 || opts.MaxPrice > 0 {
		args["price_unit"] = "per_night"
		if opts.MinPrice > 0 {
			args["min_price"] = opts.MinPrice
		}
		if opts.MaxPrice > 0 {
			args["max_price"] = opts.MaxPrice
		}
	}
	if opts.MinRating > 0 {
		args["min_rating"] = max(1, opts.MinRating/2) // common 0–10, source 1–5
	}
	if opts.Pets > 0 {
		args["pets"] = true
	}
	for _, code := range sources.AmenityValues("landing", opts.Amenities) {
		args[code] = true
	}
	switch nativeHotelOrder(opts) {
	case "price", "cheapest", "price_low_to_high":
		args["sort_by"] = "price_asc"
	case "expensive", "price_high_to_low":
		args["sort_by"] = "price_desc"
	case "rating", "ratings":
		// The source only advertises descending rating. An ascending
		// request can rank fetched rows locally, not reverse the source cap.
		if opts.SortOrder != "asc" {
			args["sort_by"] = "rating_desc"
		}
	case "newest", "recent":
		args["sort_by"] = "newest"
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	client, err := mcpbridge.Open(ctx, mcpbridge.Config{
		URL: landingBaseURL + "/mcp/public", Transport: "http", TimeoutSeconds: 30,
		Headers: map[string]string{"User-Agent": "trvl"},
	})
	if err != nil {
		return nil, fmt.Errorf("landing search: %w", err)
	}
	defer client.Close()
	limit := min(max(opts.MaxPages, 1), maxPages)
	seen := make(map[string]bool)
	var results []models.HotelResult
	for page := 1; page <= limit; page++ {
		if err := landingLimiter.Wait(ctx); err != nil {
			return results, err
		}
		args["page"] = page
		response, err := client.Call(ctx, "search_apartments_tool", args)
		var data landingPublicPage
		if err == nil {
			err = json.Unmarshal(response.Data, &data)
		}
		if err == nil && (data.Homes == nil || data.Page != page || data.DisplayCity.Slug != city.Slug || !strings.EqualFold(data.DisplayCity.State, city.State)) {
			err = fmt.Errorf("landing: search did not confirm the requested city and page")
		}
		if err != nil {
			if page == 1 {
				return nil, fmt.Errorf("landing search: %w", err)
			}
			opts.markLimited("page_failed")
			break
		}
		before := len(seen)
		eligible, valid := 0, 0
		for _, item := range data.Homes {
			if item.Slug == "" || seen[item.Slug] {
				continue
			}
			seen[item.Slug] = true
			if item.State != city.State || item.Bedrooms != nil && *item.Bedrooms < opts.MinBedrooms || item.Bathrooms != nil && *item.Bathrooms < float64(opts.MinBathrooms) {
				continue
			}
			eligible++
			if h, ok := landingPublicResult(item, opts); ok {
				results = append(results, h)
				valid++
			} else {
				opts.markLimited("invalid_listings")
			}
		}
		if page == 1 && eligible > 0 && valid == 0 {
			return nil, fmt.Errorf("landing: no usable USD quotes for the requested dates")
		}
		if data.TotalCount > 0 && len(seen) >= data.TotalCount || len(data.Homes) == 0 {
			break
		}
		if page > 1 && len(seen) == before {
			opts.markLimited("repeated_page")
			break
		}
		if data.TotalPages > 0 && page >= data.TotalPages {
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

func landingPublicDestination(ctx context.Context, location string) (landingPublicCity, error) {
	body, err := landingGet(ctx, landingBaseURL+"/api/public/markets", "application/json")
	if err != nil {
		return landingPublicCity{}, fmt.Errorf("landing markets: %w", err)
	}
	var directory struct {
		Markets []struct{ Cities []landingPublicCity }
	}
	if json.Unmarshal(body, &directory) != nil || directory.Markets == nil {
		return landingPublicCity{}, fmt.Errorf("landing: missing public city directory")
	}
	parts := strings.Split(location, ",")
	key := bluegroundToken(parts[0])
	var matches []landingPublicCity
	for _, market := range directory.Markets {
		for _, city := range market.Cities {
			if key != bluegroundToken(city.Name) && key != city.Slug {
				continue
			}
			valid := true
			for _, qualifier := range parts[1:] {
				q := bluegroundToken(qualifier)
				if q == "" || q == strings.ToLower(city.State) || bluegroundCountries[q] == "us" {
					continue
				}
				known, ok := bluegroundMarkets[bluegroundToken(city.Name)]
				if ok && known.country == "us" && slices.Contains(known.regions, q) {
					continue
				}
				valid = false
			}
			if valid && !slices.ContainsFunc(matches, func(c landingPublicCity) bool { return c.Slug == city.Slug }) {
				matches = append(matches, city)
			}
		}
	}
	if len(matches) != 1 {
		return landingPublicCity{}, fmt.Errorf("landing: city must match one published city and state: %w", models.ErrNotApplicable)
	}
	return matches[0], nil
}

func landingPublicResult(item landingPublicHome, opts HotelSearchOptions) (models.HotelResult, bool) {
	u, err := url.Parse(item.HomeURL)
	if err != nil || u.Scheme != "https" || u.Host != "www.hellolanding.com" || u.User != nil ||
		!landingHomeSlugRe.MatchString(item.Slug) || u.Path != "/homes/"+item.Slug || item.Currency != "USD" {
		return models.HotelResult{}, false
	}
	if opts.CheckIn != "" && (u.Query().Get("startDate") != opts.CheckIn || u.Query().Get("endDate") != opts.CheckOut) {
		return models.HotelResult{}, false
	}
	item.StartDate, item.EndDate, item.Monthly = u.Query().Get("startDate"), u.Query().Get("endDate"), item.IsPriceMonthly
	price, basis := landingMonthlyQuote(item.landingHome, "", opts), models.PriceBasisMonthly
	if ci, co, valid := stayDates(opts); price == 0 && valid && strings.TrimSpace(item.DisplayPriceLabel) == fmt.Sprintf("for %d nights", int(co.Sub(ci).Hours()/24)) {
		// For a multi-month exact stay the card can give a full-period amount.
		// Preserve that unit instead of calling the total a monthly rent.
		price, basis = landingPrice(item.landingHome), models.PriceBasisRoomTotal
	}
	if price <= 0 {
		return models.HotelResult{}, false
	}
	u.RawQuery, u.Fragment = "", ""
	layout := map[string]any{"price_note": item.PriceNote}
	if item.Bedrooms != nil {
		layout["bedrooms"] = *item.Bedrooms
	}
	if item.Bathrooms != nil {
		layout["bathrooms"] = *item.Bathrooms
	}
	if item.MinimumNightlyStay > 0 {
		layout["minimum_stay_nights"] = item.MinimumNightlyStay
	}
	facts, _ := json.Marshal(layout)
	detail := models.HotelSourceDetails{Source: "landing", Details: facts}
	h := models.HotelResult{
		HotelID: item.Slug, Name: item.Name, BookingURL: u.String(), ImageURL: item.HeroImageURL,
		Price: price, Currency: item.Currency, PriceBasis: basis, PropertyType: "apartment",
		Address: item.Address, Lat: item.Latitude, Lon: item.Longitude,
		MinStayNights: item.MinimumNightlyStay, PriceConfidence: models.PriceConfidenceUnverified,
		PriceWarnings: []string{"occupancy_unverified"},
	}
	if rating := item.Property.MemberRating.Average; rating != nil {
		scale := 5.0
		h.Rating = *rating * 2
		detail.Rating, detail.RatingScale, detail.ReviewCount = rating, &scale, item.Property.MemberRating.Count
		if detail.ReviewCount != nil {
			h.ReviewCount = *detail.ReviewCount
		}
	}
	h.SourceDetails = []models.HotelSourceDetails{detail}
	taxes := false
	source := models.PriceSource{Provider: "landing", Price: price, Currency: item.Currency, PriceBasis: basis,
		BookingURL: h.BookingURL, TaxesFeesIncluded: &taxes, PriceConfidence: models.PriceConfidenceUnverified}
	if basis == models.PriceBasisRoomTotal {
		source.CheckIn, source.CheckOut = opts.CheckIn, opts.CheckOut
	}
	h.Sources = []models.PriceSource{source}
	return h, true
}
