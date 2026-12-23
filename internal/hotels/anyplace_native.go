package hotels

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

// Source: public SearchPage/SearchMetadata documents and the site's filter
// builder. Only results belong to the requested period. Suggested properties
// on different dates or in other neighborhoods are deliberately not queried.
const anyplaceSearchQuery = `query SearchPage($filter:SearchFilterInput!,$first:Int,$after:String,$moveInDate:ISO8601Date,$moveOutDate:ISO8601Date,$guests:Int,$hasDates:Boolean!){
 search(filter:$filter){results(first:$first,after:$after){
 nodes{id name slug address propertyType city{slug} currency{code} minimumStay maximumStay petsAllowed latitude longitude
 hotelAmenities{amenity{id keyword name}}
 rooms{id name available(moveInDate:$moveInDate,moveOutDate:$moveOutDate)
 rent(moveInDate:$moveInDate,moveOutDate:$moveOutDate,numberOfGuests:$guests) @include(if:$hasDates)
 occupancyLimit numberOfBedrooms numberOfBathrooms numberOfBeds basePrice{baseMonthlyRate currency}
 roomAmenities{amenity{id keyword name}} photos{url}}}
 pageInfo{hasNextPage endCursor} totalCount
 }}}`

func anyplaceNativeFilter(slug string, opts HotelSearchOptions) map[string]any {
	query := "San Francisco"
	if slug == "manhattan-new-york-city" {
		query = "Manhattan New York City"
	}
	f := map[string]any{"query": query, "guests": max(1, opts.Guests+opts.Infants), "orderBy": "low_to_high"}
	if _, _, ok := stayDates(opts); ok {
		f["moveInDate"], f["moveOutDate"] = opts.CheckIn, opts.CheckOut
	}
	if order := sources.HotelOrderingFor("anyplace", opts.Sort, opts.SortOrder).SourceOrder; order != "" {
		f["orderBy"] = order
	}
	switch opts.RoomType {
	case "entire_home":
		f["spaceTypes"] = []int{1}
	case "private_room":
		f["spaceTypes"] = []int{2}
	case "shared_room":
		f["spaceTypes"] = []int{3}
	}
	switch opts.PropertyType {
	case "hotel":
		f["categoryTypes"] = []int{0}
	case "apartment":
		f["categoryTypes"] = []int{1}
	case "house":
		f["categoryTypes"] = []int{3}
	}
	for _, code := range sources.AmenityValues("anyplace", opts.Amenities) {
		family, value, ok := strings.Cut(code, ":")
		id, err := strconv.Atoi(value)
		if !ok || err != nil || id < 1 || !slices.Contains([]string{"unitAmenities", "propertyAmenities", "rules"}, family) {
			continue
		}
		ids, _ := f[family].([]int)
		if !slices.Contains(ids, id) {
			f[family] = append(ids, id)
		}
	}
	if opts.Pets > 0 {
		ids, _ := f["rules"].([]int)
		if !slices.Contains(ids, 12) {
			f["rules"] = append(ids, 12)
		}
	}
	// Its bedroom selector is exact ("1 Bedroom", "2 Bedrooms", "Studio"),
	// not a minimum. Apply common minimums against returned room facts.
	return f
}

func searchAnyplaceNative(ctx context.Context, slug string, opts HotelSearchOptions) ([]models.HotelResult, error) {
	opts = monthlyProviderOptions("anyplace", opts)
	_, _, dated := stayDates(opts)
	filter := anyplaceNativeFilter(slug, opts)
	if lo, hi, ok := nativeBudget(ctx, opts, "USD", 30); ok {
		filter["priceMin"], filter["priceMax"] = lo, hi
	}
	variables := map[string]any{"filter": filter, "first": 20, "guests": max(1, opts.Guests+opts.Infants), "hasDates": dated}
	if dated {
		variables["moveInDate"], variables["moveOutDate"] = opts.CheckIn, opts.CheckOut
	}
	limit := min(max(opts.MaxPages, 1), maxPages)
	seen, cursors := map[string]bool{}, map[string]bool{}
	var rows []models.HotelResult
	for page := 1; page <= limit; page++ {
		// The production base is fixed; tests replace it with a local server.
		data, err := rentalGraphQL(ctx, models.SourceRef{Source: "anyplace", URL: anyplaceBaseURL}, "/api/graphql", anyplaceSearchQuery, variables)
		connection := rentalPath(data, "search", "results")
		nodes, valid := connection["nodes"].([]any)
		if err == nil && (!valid || len(nodes) == 0 && rentalNumber(connection["totalCount"]) > 0) {
			err = fmt.Errorf("Anyplace supplied no main search connection: %w", models.ErrParseFailed)
		}
		if err != nil {
			if page == 1 {
				return nil, err
			}
			opts.markLimited("page_failed")
			break
		}
		added, malformed := 0, false
		for _, raw := range nodes {
			node := rentalMap(raw)
			id := rentalText(node["id"])
			if id == "" || !anyplaceSlugPattern.MatchString(rentalText(node["slug"])) || rentalText(rentalPath(node, "city")["slug"]) != slug {
				malformed = true
				continue
			}
			if seen[id] {
				continue
			}
			seen[id], added = true, added+1
			if h, ok := anyplaceNativeRow(node, slug, opts); ok {
				rows = append(rows, h)
			}
		}
		if malformed {
			opts.markLimited("invalid_listings")
		}
		info := rentalPath(connection, "pageInfo")
		next, known := info["hasNextPage"].(bool)
		if !known {
			opts.markLimited("pagination_unknown")
			break
		}
		if !next {
			break
		}
		cursor := rentalText(info["endCursor"])
		if added == 0 || cursor == "" || cursors[cursor] {
			opts.markLimited("repeated_page")
			break
		}
		if page == limit {
			opts.markLimited("page_limit")
			break
		}
		cursors[cursor], variables["after"] = true, cursor
	}
	sortHotels(rows, nativeHotelOrder(opts), opts.CenterLat, opts.CenterLon)
	return rows, nil
}

func anyplaceNativeRow(node map[string]any, slug string, opts HotelSearchOptions) (models.HotelResult, bool) {
	ci, co, dated := stayDates(opts)
	nights := int(co.Sub(ci).Hours() / 24)
	minimum, maximum := int(rentalNumber(node["minimumStay"])), int(rentalNumber(node["maximumStay"]))
	if dated && (minimum > 0 && nights < minimum || maximum > 0 && nights > maximum) {
		return models.HotelResult{}, false
	}
	if allowed, ok := node["petsAllowed"].(bool); opts.Pets > 0 && ok && !allowed {
		return models.HotelResult{}, false
	}
	var chosen map[string]any
	var price float64
	currency := rentalText(rentalPath(node, "currency")["code"])
	rooms, _ := node["rooms"].([]any)
	for _, raw := range rooms {
		room := rentalMap(raw)
		capacity := int(rentalNumber(room["occupancyLimit"]))
		if capacity > 0 && max(1, opts.Guests+opts.Infants) > capacity ||
			rentalNumber(room["numberOfBedrooms"]) < float64(opts.MinBedrooms) ||
			rentalNumber(room["numberOfBathrooms"]) < float64(opts.MinBathrooms) ||
			rentalNumber(room["numberOfBeds"]) < float64(opts.MinBeds) {
			continue
		}
		base := rentalPath(room, "basePrice")
		rate, rateCurrency := rentalNumber(base["baseMonthlyRate"]), rentalText(base["currency"])
		if dated {
			if available, ok := room["available"].(bool); !ok || !available {
				continue
			}
			rate = rentalNumber(room["rent"])
		}
		if rate <= 0 || math.IsInf(rate, 0) || math.IsNaN(rate) || !bluegroundCurrencyRe.MatchString(rateCurrency) || currency != rateCurrency {
			continue
		}
		if chosen == nil || rate < price {
			chosen, price = room, rate
		}
	}
	if chosen == nil || rentalText(node["name"]) == "" {
		return models.HotelResult{}, false
	}
	link := "https://www.anyplace.com/listings/" + slug + "/" + rentalText(node["slug"])
	warning := "undated_monthly_base_rate"
	if dated {
		warning = "dated_monthly_rent_before_fees"
	}
	propertyType := anyplacePropertyType(rentalText(node["propertyType"]))
	h := models.HotelResult{
		Name: rentalText(node["name"]), HotelID: rentalText(node["id"]), BookingURL: link, Address: rentalText(node["address"]),
		Lat: rentalNumber(node["latitude"]), Lon: rentalNumber(node["longitude"]), PropertyType: propertyType, MinStayNights: minimum,
		Price: price, PriceBasis: models.PriceBasisMonthly, Currency: currency, PriceConfidence: models.PriceConfidenceUnverified,
		PriceWarnings: []string{warning}, Description: "Monthly rent for the selected room. Use get_details for the complete stay, mandatory charges and deposit.",
	}
	photos, _ := chosen["photos"].([]any)
	var urls []string
	for _, raw := range photos {
		if u := rentalText(rentalMap(raw)["url"]); strings.HasPrefix(u, "https://cdn.anyplace.com/") {
			urls = append(urls, u)
		}
	}
	if len(urls) > 0 {
		h.ImageURL = urls[0]
	}
	for _, group := range []any{node["hotelAmenities"], chosen["roomAmenities"]} {
		items, _ := group.([]any)
		for _, raw := range items {
			amenity := rentalPath(raw, "amenity")
			if name := sources.CanonicalAmenity(rentalText(amenity["keyword"])); name != "" && !slices.Contains(h.Amenities, name) {
				h.Amenities = append(h.Amenities, name)
			}
		}
	}
	facts, _ := json.Marshal(map[string]any{"room_id": chosen["id"], "capacity": chosen["occupancyLimit"], "bedrooms": chosen["numberOfBedrooms"], "bathrooms": chosen["numberOfBathrooms"], "beds": chosen["numberOfBeds"], "available": chosen["available"], "check_in": opts.CheckIn, "check_out": opts.CheckOut})
	h.SourceDetails = []models.HotelSourceDetails{{Source: "anyplace", ImageURLs: urls, Amenities: h.Amenities, Details: facts}}
	h.Sources = []models.PriceSource{{Provider: "anyplace", Price: price, PriceBasis: models.PriceBasisMonthly, Currency: currency, BookingURL: link,
		PriceConfidence: models.PriceConfidenceUnverified, CheckIn: opts.CheckIn, CheckOut: opts.CheckOut}}
	return h, true
}
