package hotels

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/MikkoParkkola/trvl/internal/models"
)

// Only these US markets were checked against both a city card and its
// listing's basePrice.currency. Never assign the request currency to a rent.
func anyplaceMarket(location string) string {
	// Preserve unknown qualifiers, including non-ASCII country names. The
	// legacy URL slugger drops them and could accidentally select a US city.
	city := strings.Join(strings.FieldsFunc(strings.ToLower(location), func(r rune) bool {
		return strings.ContainsRune(" ,-/.", r)
	}), "-")
	for _, suffix := range []string{"-united-states-of-america", "-united-states", "-usa", "-us"} {
		if strings.HasSuffix(city, suffix) {
			city = strings.TrimSuffix(city, suffix)
			break
		}
	}
	switch city {
	case "san-francisco", "san-francisco-ca", "san-francisco-california":
		return "san-francisco"
	case "new-york", "new-york-city", "nyc", "new-york-ny", "new-york-city-ny", "new-york-new-york", "manhattan-new-york-city":
		return "manhattan-new-york-city"
	}
	return ""
}

type anyplaceMarketPage struct {
	Query struct{ CitySlug string }
	Props struct {
		PageProps struct {
			City struct {
				Slug    string
				Country struct{ Code string }
			}
			SearchItemList []struct{ URL string }
			UrqlState      map[string]struct{ Data string }
		}
	}
}

type anyplaceMarketResults struct {
	Nodes []struct {
		ID, Name, Slug, Address  string
		City                     struct{ Slug string }
		Latitude, Longitude      float64
		MinimumStay, MaximumStay int
		IsPreLaunch              bool
		Rooms                    []struct {
			BasePrice struct {
				BaseMonthlyRate float64
				Currency        string
			}
			MoveInFrom, NextAvailableDate string
			OccupancyLimit                int
			Photos                        []struct{ URL string }
		}
	}
	PageInfo   struct{ HasNextPage bool }
	TotalCount int
}

// Read only the main search connection. The page also carries suggestions
// for other dates and neighborhoods that do not belong to this search.
func parseAnyplaceMarket(body []byte, slug string, opts HotelSearchOptions) ([]models.HotelResult, error) {
	m := anyplaceNextDataRe.FindSubmatch(body)
	var page anyplaceMarketPage
	if len(m) != 2 || json.Unmarshal(m[1], &page) != nil {
		return nil, fmt.Errorf("anyplace city data: %w", models.ErrParseFailed)
	}
	props := page.Props.PageProps
	if slug == "" || anyplaceMarket(slug) != slug || page.Query.CitySlug != slug || props.City.Slug != slug || props.City.Country.Code != "US" {
		return nil, fmt.Errorf("anyplace city mismatch: %w", models.ErrParseFailed)
	}
	var results *anyplaceMarketResults
	for _, state := range props.UrqlState {
		var data struct {
			Search struct{ Results *anyplaceMarketResults }
		}
		if json.Unmarshal([]byte(state.Data), &data) != nil || data.Search.Results == nil {
			continue
		}
		if results != nil {
			return nil, fmt.Errorf("anyplace ambiguous inventory: %w", models.ErrParseFailed)
		}
		results = data.Search.Results
	}
	if results == nil || results.Nodes == nil || len(results.Nodes) == 0 && (results.TotalCount > 0 || len(props.SearchItemList) > 0) {
		return nil, fmt.Errorf("anyplace missing inventory: %w", models.ErrParseFailed)
	}
	if results.PageInfo.HasNextPage || results.TotalCount > len(results.Nodes) {
		opts.markLimited("page_limit")
	}

	urls := make(map[string]bool, len(props.SearchItemList))
	for _, item := range props.SearchItemList {
		urls[item.URL] = true
	}
	ci, co, dated := stayDates(opts)
	nights := int(co.Sub(ci).Hours() / 24)
	var rows []models.HotelResult
	invalid := 0
	for _, node := range results.Nodes {
		url := "https://www.anyplace.com/listings/" + slug + "/" + node.Slug
		if node.City.Slug != slug || node.ID == "" || node.Name == "" || !anyplaceSlugPattern.MatchString(node.Slug) || !urls[url] || len(node.Rooms) == 0 {
			invalid++
			continue
		}
		if node.IsPreLaunch || dated && node.MaximumStay > 0 && nights > node.MaximumStay {
			continue
		}
		// Prefer the cheapest eligible unit. The provider's base rent excludes
		// charges and promotions, and supplies no per-stay availability check.
		best := -1
		for i, room := range node.Rooms {
			if room.BasePrice.BaseMonthlyRate <= 0 {
				invalid++
				continue
			}
			if room.OccupancyLimit > 0 && opts.Guests > room.OccupancyLimit {
				continue
			}
			if dated && (room.MoveInFrom > opts.CheckIn || room.NextAvailableDate > opts.CheckIn) {
				continue
			}
			if best < 0 || room.BasePrice.BaseMonthlyRate < node.Rooms[best].BasePrice.BaseMonthlyRate {
				best = i
			}
		}
		if best < 0 {
			continue
		}
		room := node.Rooms[best]
		price := room.BasePrice.BaseMonthlyRate
		currency := room.BasePrice.Currency
		warnings := []string{"undated_monthly_base_rate"}
		if currency == "" {
			currency = "USD"
			warnings = append(warnings, "currency_inferred_from_market")
		}
		h := models.HotelResult{
			Name: node.Name, HotelID: node.ID, PropertyType: "apartment", Address: node.Address,
			BookingURL: url, Lat: node.Latitude, Lon: node.Longitude, MinStayNights: node.MinimumStay,
			Price: price, Currency: currency, PriceBasis: models.PriceBasisMonthly,
			PriceConfidence: models.PriceConfidenceUnverified, PriceWarnings: warnings,
			Description: "Base monthly rent before charges. Verify the requested dates and final price.",
			Sources: []models.PriceSource{{
				Provider: "anyplace", Price: price, Currency: currency, BookingURL: url,
				PriceBasis: models.PriceBasisMonthly, PriceConfidence: models.PriceConfidenceUnverified,
			}},
		}
		if len(room.Photos) > 0 && strings.HasPrefix(room.Photos[0].URL, "https://cdn.anyplace.com/") {
			h.ImageURL = room.Photos[0].URL
		}
		rows = append(rows, h)
	}
	if invalid > 0 {
		if len(rows) == 0 {
			return nil, fmt.Errorf("anyplace invalid listings: %w", models.ErrParseFailed)
		}
		opts.markLimited("invalid_listings")
	}
	return rows, nil
}

var anyplaceSlugPattern = regexp.MustCompile("^[A-Za-z0-9_-]+$")
