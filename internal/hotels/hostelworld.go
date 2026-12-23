package hotels

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"github.com/MikkoParkkola/trvl/internal/models"
)

var hostelworldEnabled = true

type hostelworldCity struct {
	ID                      int
	Type, Name, EnglishName string
}

// Autocomplete also returns popular places, properties and nearby towns.
// Keep the provider's order for a bare city, but never ignore a supplied country.
func hostelworldCityID(location string, hits []hostelworldCity) string {
	city, country := haDestinationFromLocation(location)
	for _, hit := range hits {
		if hit.Type != "city" || hit.ID <= 0 {
			continue
		}
		for _, label := range []string{hit.EnglishName, hit.Name} {
			name, region := haDestinationFromLocation(label)
			if haHitMatchesRequestedDestination(name, region, city, country) {
				return strconv.Itoa(hit.ID)
			}
		}
	}
	return ""
}

func SearchHostelworld(ctx context.Context, location string, opts HotelSearchOptions) ([]models.HotelResult, error) {
	if !hostelworldEnabled {
		return nil, nil
	}
	if _, _, ok := stayDates(opts); !ok || len(opts.ChildrenAges) > 0 || opts.Infants > 0 || opts.Rooms > 1 {
		return nil, fmt.Errorf("Hostelworld requires a dated stay for adults and one room: %w", models.ErrNotApplicable)
	}
	city, _ := haDestinationFromLocation(location)
	client, err := newHostelworldClient(ctx)
	if err != nil {
		return nil, err
	}
	var hits []hostelworldCity
	if err := client.getJSON(ctx, "https://prod.apigee.hostelworld.com/autocomplete-service/v1/autocomplete/web?text="+url.QueryEscape(city)+"&v=control", &hits); err != nil {
		return nil, err
	}
	id := hostelworldCityID(location, hits)
	if id == "" {
		return nil, fmt.Errorf("Hostelworld city not found: %w", models.ErrNotApplicable)
	}
	properties, err := client.fetch(ctx, id, opts)
	if err != nil {
		return nil, err
	}
	return hostelworldRows(properties, city, opts), nil
}

func hostelworldSlug(s string) string {
	return url.PathEscape(strings.Join(strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }), "-"))
}

func hostelworldRows(properties []hostelworldProperty, city string, opts HotelSearchOptions) []models.HotelResult {
	var rows []models.HotelResult
	guests := max(1, opts.Guests)
	query := url.Values{"from": {opts.CheckIn}, "to": {opts.CheckOut}, "guests": {strconv.Itoa(guests)}}.Encode()
	for _, p := range properties {
		if p.ID <= 0 || strings.TrimSpace(p.Name) == "" {
			continue
		}
		kind := strings.ToLower(p.Type)
		if opts.PropertyType != "" && kind != opts.PropertyType {
			continue
		}
		id := strconv.Itoa(p.ID)
		propertyCity := p.City.Name
		if propertyCity == "" {
			propertyCity = city
		}
		link := "https://www.hostelworld.com/pwa/hosteldetails.php/" + hostelworldSlug(p.Name) + "/" + hostelworldSlug(propertyCity) + "/" + id + "?" + query
		add := func(inventory, scope string, price *hostelworldPrice) {
			if price == nil || opts.HostelworldInventory != "" && opts.HostelworldInventory != "both" && opts.HostelworldInventory != inventory {
				return
			}
			amount, err := strconv.ParseFloat(price.Value, 64)
			if err != nil || amount <= 0 || math.IsNaN(amount) || math.IsInf(amount, 0) {
				return
			}
			src := models.PriceSource{
				Provider: "hostelworld", Price: amount, NightlyPrice: amount, Currency: strings.ToUpper(price.Currency),
				PriceScope: scope, PriceBasis: models.PriceBasisRoomNightly, PriceConfidence: models.PriceConfidenceUnverified,
				Provenance: models.PriceEstimated, CheckIn: opts.CheckIn, CheckOut: opts.CheckOut, BookingURL: link,
				Warnings: []string{"room_not_verified", "taxes_not_confirmed"},
			}
			rows = append(rows, models.HotelResult{
				HostelworldInventory: inventory, HotelID: "hostelworld:" + id, Name: p.Name, PropertyType: kind,
				Address: p.Address1, Lat: p.Latitude, Lon: p.Longitude, BookingURL: link,
				Rating: float64(p.OverallRating.Overall) / 10, RatingScale: 10, ReviewCount: p.OverallRating.NumberOfRatings,
				Price: amount, Currency: src.Currency, NightlyPrice: amount, PriceScope: scope,
				PriceBasis: src.PriceBasis, PriceConfidence: src.PriceConfidence, Sources: models.HotelSources{src},
			})
		}
		if opts.RoomType == "" || opts.RoomType == "shared_room" {
			add("beds", "per_person", p.LowestAverageDormPricePerNight)
		}
		if opts.RoomType == "" || opts.RoomType == "private_room" || opts.RoomType == "hotel_room" {
			add("rooms", "per_room", p.LowestAveragePrivatePricePerNight)
		}
	}
	return rows
}
