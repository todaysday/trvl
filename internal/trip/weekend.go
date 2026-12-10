package trip

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/MikkoParkkola/trvl/internal/explore"
	"github.com/MikkoParkkola/trvl/internal/flights"
	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/preferences"
)

// WeekendOptions configures a weekend getaway search.
type WeekendOptions struct {
	Month     string  // Month to search in, e.g. "july-2026" or "2026-07"
	MaxBudget float64 // Maximum total budget (flight + hotel)
	Nights    int     // Number of nights (default: 2)
}

// WeekendDestination is a single destination in the weekend getaway results.
type WeekendDestination struct {
	Destination       string  `json:"destination"`
	AirportCode       string  `json:"airport_code"`
	FlightPrice       float64 `json:"flight_price"`
	HotelPrice        float64 `json:"hotel_price"` // total for the requested stay
	HotelNightlyPrice float64 `json:"hotel_nightly_price,omitempty"`
	HotelName         string  `json:"hotel_name,omitempty"`
	Total             float64 `json:"total"`
	Currency          string  `json:"currency"`
	Stops             int     `json:"stops"`
	AirlineName       string  `json:"airline_name,omitempty"`
}

// WeekendResult is the top-level response for a weekend getaway search.
type WeekendResult struct {
	Success      bool                 `json:"success"`
	Origin       string               `json:"origin"`
	Month        string               `json:"month"`
	Nights       int                  `json:"nights"`
	Count        int                  `json:"count"`
	Destinations []WeekendDestination `json:"destinations"`
	Error        string               `json:"error,omitempty"`
}

// defaults fills in zero-value fields.
func (o *WeekendOptions) defaults() {
	if o.Nights <= 0 {
		o.Nights = 2
	}
}

// parseMonth parses month strings like "july-2026", "2026-07", "jul-2026".
// Depart on the first Friday. For the default two-night stay, return Sunday.
func parseMonth(month string, duration ...int) (departDate, returnDate string, displayMonth string, err error) {
	formats := []string{
		"January-2006", "january-2006",
		"Jan-2006", "jan-2006",
		"2006-01",
	}

	var t time.Time
	for _, f := range formats {
		t, err = time.Parse(f, month)
		if err == nil {
			break
		}
	}
	if err != nil {
		return "", "", "", fmt.Errorf("invalid month %q: use format like july-2026 or 2026-07", month)
	}

	displayMonth = t.Format("January 2006")

	// Find first Friday of the month.
	d := t
	for d.Weekday() != time.Friday {
		d = d.AddDate(0, 0, 1)
	}
	departDate = d.Format("2006-01-02")
	nights := 2
	if len(duration) > 0 && duration[0] > 0 {
		nights = duration[0]
	}
	returnDate = d.AddDate(0, 0, nights).Format(time.DateOnly)

	return departDate, returnDate, displayMonth, nil
}

// FindWeekendGetaways searches for cheap weekend getaway destinations from an origin.
//
// It uses the explore API to find the cheapest destinations, then searches
// real hotel prices for each with user preferences applied. Results are
// ranked by total cost (flight round-trip + cheapest qualifying hotel).
func FindWeekendGetaways(ctx context.Context, origin string, opts WeekendOptions) (*WeekendResult, error) {
	opts.defaults()

	if origin == "" {
		return nil, fmt.Errorf("origin airport is required")
	}

	departDate, returnDate, displayMonth, err := parseMonth(opts.Month, opts.Nights)
	if err != nil {
		return nil, err
	}

	client := newCompoundSearchClient()

	exploreOpts := explore.ExploreOptions{
		DepartureDate: departDate,
		ReturnDate:    returnDate,
		Adults:        1,
	}

	exploreResult, err := explore.SearchExplore(ctx, client, origin, exploreOpts)
	if err != nil {
		return nil, fmt.Errorf("explore destinations: %w", err)
	}

	// Detect the actual API currency.
	apiCurrency := ""
	if len(exploreResult.Destinations) > 0 {
		apiCurrency = strings.ToUpper(strings.TrimSpace(flights.DetectSourceCurrencyWithClient(ctx, client, origin, exploreResult.Destinations[0].AirportCode)))
		if apiCurrency == "" {
			return nil, fmt.Errorf("cannot combine flight and hotel prices without a confirmed Explore currency")
		}
	}

	// Sort by flight price, take top 10 for hotel search.
	dests := make([]models.ExploreDestination, 0, len(exploreResult.Destinations))
	for _, d := range exploreResult.Destinations {
		if d.Price > 0 && (opts.MaxBudget <= 0 || d.Price < opts.MaxBudget) {
			dests = append(dests, d)
		}
	}
	sort.SliceStable(dests, func(i, j int) bool {
		return dests[i].Price < dests[j].Price
	})
	if len(dests) > 10 {
		dests = dests[:10]
	}

	// Load user preferences for hotel filtering.
	prefs, _ := preferences.Load()

	// Search real hotel prices with bounded concurrency.
	// Concurrency=3 (not 5): each hotel search fetches a full HTML page (~0.5-1MB).
	// With 10 destinations, 5 concurrent searches peaked at ~10MB of live HTML
	// bodies + JSON parse trees, triggering OOM on constrained systems.
	var mu sync.Mutex
	hotelPrices := make(map[int]*weekendHotelResult)

	sem := make(chan struct{}, 3)
	var wg sync.WaitGroup

	for i, d := range dests {
		wg.Add(1)
		go func(idx int, dest models.ExploreDestination) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			cityName := dest.CityName
			if cityName == "" {
				cityName = models.LookupAirportName(dest.AirportCode)
			}

			hotelOpts := hotels.HotelSearchOptions{
				Currency: apiCurrency,
				CheckIn:  departDate,
				CheckOut: returnDate,
				Guests:   1,
				Sort:     "cheapest",
				MaxPages: 1, // single page: we only need cheapest hotel per destination
			}
			if prefs != nil {
				if prefs.MinHotelStars > 0 {
					hotelOpts.Stars = prefs.MinHotelStars
				}
				if prefs.MinHotelRating > 0 {
					hotelOpts.MinRating = prefs.MinHotelRating
				}
				if prefs.BudgetPerNightMax > 0 {
					hotelOpts.MaxPrice = prefs.BudgetPerNightMax
				}
			}

			hr, searchErr := hotels.SearchHotelsWithClient(ctx, client, cityName, hotelOpts)
			if searchErr != nil || hr == nil || !hr.Success || len(hr.Hotels) == 0 {
				return
			}

			filtered := hr.Hotels
			if prefs != nil {
				filtered = preferences.FilterHotels(filtered, cityName, prefs)
			}
			if len(filtered) == 0 {
				return
			}

			cheapest := models.CheapestHotelStay(filtered, opts.Nights, apiCurrency)
			nightly, total := cheapest.StayPrices(opts.Nights)
			if total <= 0 {
				return
			}

			mu.Lock()
			hotelPrices[idx] = &weekendHotelResult{
				perNight: nightly,
				total:    total,
				name:     cheapest.Name,
				currency: cheapest.Currency,
			}
			mu.Unlock()
		}(i, d)
	}
	wg.Wait()

	results := assembleWeekendResults(dests, hotelPrices, opts.MaxBudget, apiCurrency)

	return &WeekendResult{
		Success:      true,
		Origin:       origin,
		Month:        displayMonth,
		Nights:       opts.Nights,
		Count:        len(results),
		Destinations: results,
	}, nil
}

// weekendHotelResult holds the cheapest hotel price for one destination.
type weekendHotelResult struct {
	perNight float64
	total    float64
	name     string
	currency string
}

// assembleWeekendResults builds the ranked destination list from explore
// destinations and their hotel prices. Results are sorted by total cost.
func assembleWeekendResults(dests []models.ExploreDestination, hotelPrices map[int]*weekendHotelResult, maxBudget float64, apiCurrency string) []WeekendDestination {
	var results []WeekendDestination
	for i, d := range dests {
		hp := hotelPrices[i]
		if hp == nil || hp.total <= 0 || d.Price <= 0 || apiCurrency == "" || (hp.currency != "" && !strings.EqualFold(apiCurrency, hp.currency)) {
			continue // A combined total requires positive amounts in one currency.
		}

		total := d.Price + hp.total
		if maxBudget > 0 && total > maxBudget {
			continue
		}

		cityName := d.CityName
		if cityName == "" {
			cityName = models.LookupAirportName(d.AirportCode)
		}

		results = append(results, WeekendDestination{
			Destination:       cityName,
			AirportCode:       d.AirportCode,
			FlightPrice:       d.Price,
			HotelPrice:        hp.total,
			HotelNightlyPrice: hp.perNight,
			HotelName:         hp.name,
			Total:             total,
			Currency:          apiCurrency,
			Stops:             d.Stops,
			AirlineName:       d.AirlineName,
		})
	}

	sort.SliceStable(results, func(i, j int) bool {
		return results[i].Total < results[j].Total
	})

	return results
}
