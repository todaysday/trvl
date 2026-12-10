package travelmcp

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/mcpbridge"
	"github.com/MikkoParkkola/trvl/internal/models"
)

func searchOpenBNB(ctx context.Context, client *mcpbridge.Client, req HotelRequest) ([]models.HotelResult, error) {
	args := map[string]any{"location": req.Location, "checkin": req.CheckIn, "checkout": req.CheckOut,
		"adults": req.Adults, "children": len(req.ChildrenAges), "currency": req.Currency, "compact": true}
	if req.MinPrice > 0 {
		args["minPrice"] = req.MinPrice
	}
	if req.MaxPrice > 0 {
		args["maxPrice"] = req.MaxPrice
	}
	if req.MinBedrooms > 0 {
		args["minBedrooms"] = req.MinBedrooms
	}
	if req.MinBeds > 0 {
		args["minBeds"] = req.MinBeds
	}
	if req.MinBathrooms > 0 {
		args["minBathrooms"] = req.MinBathrooms
	}
	if amenities := openBNBAmenityFilters(req.Amenities); len(amenities) > 0 {
		args["amenities"] = amenities
	}
	if req.MinRating > 0 && req.MinRating <= 5 {
		args["minRating"] = req.MinRating
	}
	switch req.PropertyType {
	case "house", "apartment", "guesthouse", "hotel", "cabin", "villa":
		args["buildingType"] = req.PropertyType
	case "entire_apartment":
		args["buildingType"], args["propertyType"] = "apartment", "entire_home"
	case "private_room", "shared_room", "hotel_room", "entire_home":
		args["propertyType"] = req.PropertyType
	}
	if req.Limit > 0 {
		args["targetResults"] = min(req.Limit, 100)
		args["maxPages"] = 5
	}
	r, err := client.Call(ctx, "airbnb_search", args)
	if err != nil {
		return nil, err
	}
	m, err := payload(r)
	if err != nil {
		return nil, err
	}
	rows, err := requireArray(m, "searchResults")
	if err != nil {
		return nil, err
	}
	var hotels []models.HotelResult
	for _, row := range rows {
		h, ok := mapOpenBNB(object(row), req)
		if ok {
			hotels = append(hotels, h)
		}
	}
	if pagination := object(m["autoPagination"]); len(pagination) > 0 {
		switch text(pagination, "stopReason") {
		case "page_failed", "time_limit", "page_limit", "repeated_cursor":
			return hotels, fmt.Errorf("OpenBNB pagination incomplete: %s", text(pagination, "stopReason"))
		}
		if pagination["error"] != nil && pagination["error"] != "" {
			return hotels, fmt.Errorf("OpenBNB pagination incomplete")
		}
	}
	if number(object(m["parseDiagnostics"])["skippedMalformedListings"]) > 0 {
		return hotels, fmt.Errorf("OpenBNB skipped malformed listings; results are partial")
	}
	return hotels, checkArrayParse(len(rows), len(hotels))
}

// openBNBAmenityFilters forwards only filters supported by the Airbnb connector.
func openBNBAmenityFilters(requested []string) []string {
	supported := map[string]bool{}
	for _, key := range strings.Fields("wifi kitchen washer dryer air_conditioning heating dedicated_workspace tv hair_dryer iron pool hot_tub free_parking ev_charger crib king_bed gym bbq_grill breakfast indoor_fireplace self_check_in smoking_allowed smoke_alarm carbon_monoxide_alarm waterfront step_free_access wide_guest_entrance disabled_parking step_free_bedroom wide_bedroom_entrance step_free_bathroom wide_bathroom_entrance ceiling_or_mobile_hoist shower_grab_bar toilet_grab_bar step_free_shower shower_or_bath_chair") {
		supported[key] = true
	}
	var result []string
	seen := map[string]bool{}
	for _, value := range requested {
		key := strings.NewReplacer(" ", "_", "-", "_").Replace(strings.ToLower(strings.TrimSpace(value)))
		switch key {
		case "free_wifi", "wi_fi", "free_wi_fi", "wireless_internet":
			key = "wifi"
		case "washing_machine":
			key = "washer"
		case "workspace", "work_desk":
			key = "dedicated_workspace"
		}
		if supported[key] && !seen[key] {
			result = append(result, key)
			seen[key] = true
		}
	}
	return result
}

func mapOpenBNB(m map[string]any, req HotelRequest) (models.HotelResult, bool) {
	id, name := text(m, "id"), first(text(m, "name"), text(m, "title"))
	if id == "" || name == "" {
		return models.HotelResult{}, false
	}
	u := link(m["url"])
	pricing, availability := object(m["pricing"]), object(m["availability"])
	price, basis := number(pricing["stayTotal"]), "room_total"
	if price <= 0 {
		price, basis = number(pricing["displayedNightlyRate"]), "room_nightly"
	}
	q := quote("openbnb", "Airbnb", id, u, price, text(pricing, "currency"), basis)
	datedQuote(&q, req)
	q.CheckIn, q.CheckOut = text(pricing, "checkin"), text(pricing, "checkout")
	q.Availability = first(text(availability, "matchType"), "unknown")
	q.SourceRefs = []models.SourceRef{sourceRef("openbnb", "airbnb", id, u)}
	taxes, fees := boolean(pricing["taxesIncluded"]), boolean(pricing["feesIncluded"])
	if taxes != nil && fees != nil {
		q.TaxesFeesIncluded = ptr(*taxes && *fees)
	}
	q.Warnings = stringsList(pricing["notes"])
	if q.CheckIn != req.CheckIn || q.CheckOut != req.CheckOut || q.Availability != "exact_dates" {
		q.Warnings = append(q.Warnings, "quote_does_not_confirm_full_requested_stay")
	}
	if consistent := boolean(pricing["datesMatchPrice"]); consistent != nil && !*consistent {
		q.Warnings = append(q.Warnings, "quote_dates_do_not_match_price")
		q.Availability = "date_mismatch"
	} else if q.Availability != "exact_dates" && q.Availability != "partial_stay" {
		q.Availability = "unknown_dates"
	}
	h := models.HotelResult{Name: name, HotelID: id, BookingURL: u,
		Lat: number(m["latitude"]), Lon: number(m["longitude"]), Price: q.Price, Currency: q.Currency,
		PriceBasis: q.PriceBasis, PriceConfidence: q.PriceConfidence, HeadlineProvider: "openbnb", Sources: []models.PriceSource{q}, SourceRefs: q.SourceRefs,
		Rating: number(m["rating"]), RatingScale: 5, ReviewCount: int(number(m["reviewCount"])), Description: text(m, "layout"), PriceWarnings: q.Warnings}
	images := photoURLs(m["photos"])
	if len(images) > 0 {
		h.ImageURL = images[0]
	}
	h.SourceDetails = []models.HotelSourceDetails{facts("openbnb", m, h.Rating, 5, h.ReviewCount, images, nil)}
	return h, true
}

func searchGHotels(ctx context.Context, client *mcpbridge.Client, req HotelRequest) ([]models.HotelResult, error) {
	args := map[string]any{"query": req.Location, "check_in": req.CheckIn, "check_out": req.CheckOut,
		"adults": req.Adults, "children": len(req.ChildrenAges), "child_ages": req.ChildrenAges, "currency": req.Currency, "max_results": 25}
	if req.Limit > 0 {
		args["max_results"] = min(req.Limit, 25)
	}
	switch req.Sort {
	case "price", "cheapest":
		args["sort_by"] = "LOWEST_PRICE"
	case "rating":
		args["sort_by"] = "HIGHEST_RATING"
	}
	switch req.PropertyType {
	case "apartment", "vacation_rental", "villa", "entire_apartment":
		args["property_type"] = "VACATION_RENTALS"
	}
	if req.Stars > 0 {
		var stars []int
		for i := req.Stars; i <= 5; i++ {
			stars = append(stars, i)
		}
		args["hotel_class"] = stars
	}
	if req.RefundableRequired {
		args["free_cancellation"] = true
	}
	if req.MinPrice > 0 {
		args["price_min"] = int(req.MinPrice)
	}
	if req.MaxPrice > 0 {
		args["price_max"] = int(req.MaxPrice)
	}
	r, err := client.Call(ctx, "search_hotels", args)
	if err != nil {
		return nil, err
	}
	m, err := payload(r)
	if err != nil {
		return nil, err
	}
	rows, err := requireArray(m, "results")
	if err != nil {
		return nil, err
	}
	var hotels []models.HotelResult
	for _, row := range rows {
		if h, ok := mapGHotel(object(row), req); ok {
			hotels = append(hotels, h)
		}
	}
	return hotels, checkArrayParse(len(rows), len(hotels))
}

func mapGHotel(m map[string]any, req HotelRequest) (models.HotelResult, bool) {
	name, id := text(m, "name"), text(m, "entity_key")
	if name == "" {
		return models.HotelResult{}, false
	}
	refs := []models.SourceRef{sourceRef("ghotels", "ghotels", id, "")}
	if gid := text(m, "google_hotel_id"); gid != "" {
		refs = append(refs, sourceRef("ghotels", "google_hotel_id", gid, ""))
	}
	if kgmid := text(m, "kgmid"); kgmid != "" {
		refs = append(refs, sourceRef("ghotels", "google_kgmid", kgmid, ""))
	}
	if fid := text(m, "fid"); fid != "" {
		refs = append(refs, sourceRef("ghotels", "google_fid", fid, ""))
	}
	price, rating := object(m["price"]), object(m["rating"])
	q := quote("ghotels", "", id, "", number(price["amount"]), text(price, "currency"), "lead_in")
	datedQuote(&q, req)
	q.SourceRefs = refs
	q.CheckIn, q.CheckOut = text(price, "check_in"), text(price, "check_out")
	h := models.HotelResult{Name: name, HotelID: id, SourceRefs: refs, Sources: []models.PriceSource{q}, Price: q.Price, Currency: q.Currency,
		PriceBasis: q.PriceBasis, PriceConfidence: q.PriceConfidence, HeadlineProvider: "ghotels", Lat: number(m["latitude"]), Lon: number(m["longitude"]),
		Stars: int(number(m["star_class"])), Rating: number(rating["score"]), RatingScale: 5, ReviewCount: int(number(rating["review_count"])),
		Description: text(m, "description"), Address: text(m, "address"), Amenities: stringsList(m["amenities"])}
	images := stringsList(m["image_urls"])
	if len(images) > 0 {
		h.ImageURL = images[0]
	}
	h.SourceDetails = []models.HotelSourceDetails{facts("ghotels", m, h.Rating, 5, h.ReviewCount, images, h.Amenities)}
	for _, roomValue := range array(m["rooms"]) {
		room := object(roomValue)
		for _, rateValue := range array(room["rates"]) {
			rate := object(rateValue)
			p := quote("ghotels", text(rate, "provider"), id, link(rate["booking_url"]), number(rate["price"]), text(rate, "currency"), "room_nightly")
			datedQuote(&p, req)
			p.SourceRefs = refs
			p.Warnings = []string{"provider_minimum_rate_room_type_unknown"}
			cancel := object(rate["cancellation"])
			p.CancellationPolicy = text(cancel, "description")
			switch text(cancel, "kind") {
			case "free", "free_until":
				p.Refundable = ptr(true)
			case "non_refundable":
				p.Refundable = ptr(false)
			}
			if text(cancel, "free_until") != "" {
				p.CancellationPolicy = strings.TrimSpace(p.CancellationPolicy + "; free until " + text(cancel, "free_until"))
			}
			// These parser fields default to false, so only a positive signal is evidence.
			if b := boolean(rate["includes_taxes_and_fees"]); b != nil && *b {
				p.TaxesFeesIncluded = ptr(true)
			}
			if b := boolean(rate["breakfast_included"]); b != nil && *b {
				p.Board = "breakfast"
			}
			h.Sources = append(h.Sources, p)
			// ghotels synthesizes "Standard Room". Keep the actual offer without
			// claiming that synthetic room is a verified room category.
			h.RoomTypes = append(h.RoomTypes, models.Room{Name: "", Source: "ghotels", Provider: p.Seller, ProviderURL: p.BookingURL,
				Price: p.Price, NightlyPrice: p.Price, Currency: p.Currency, PriceBasis: p.PriceBasis, PriceConfidence: "unverified",
				Refundable: p.Refundable, CancellationPolicy: p.CancellationPolicy, Board: p.Board, TaxesFeesIncluded: p.TaxesFeesIncluded,
				SourceRefs: refs, Description: "Provider minimum offer; room type was not supplied"})
		}
	}
	return h, true
}

func EnrichHotel(ctx context.Context, source string, h models.HotelResult, req HotelRequest) (models.HotelResult, error) {
	if req.Adults < 1 {
		req.Adults = 2
	}
	if req.Rooms < 1 {
		req.Rooms = 1
	}
	var id, u, namespace string
	for _, ref := range h.SourceRefs {
		valid := ref.Namespace == source || ref.Namespace == "airbnb" || ref.Namespace == "airbnb_listing" || ref.Namespace == ""
		if source == "pricewin" {
			valid = ref.Namespace == "booking" || ref.Namespace == "opentravel"
		}
		if source == "hotelscombined" {
			valid = ref.Namespace == "search_name"
		}
		if ref.Source == source && valid {
			id, u, namespace = ref.ID, ref.URL, ref.Namespace
			break
		}
	}
	if id == "" && u == "" {
		return h, fmt.Errorf("%w: no original source identifier", ErrUnsupported)
	}
	params := map[string]any{"id": id, "url": u, "namespace": namespace, "check_in": req.CheckIn, "check_out": req.CheckOut, "adults": req.Adults, "children_ages": req.ChildrenAges, "rooms": req.Rooms, "currency": req.Currency}
	data, err := Details(ctx, source, "rooms", params)
	if err != nil {
		return h, err
	}
	m := object(data)
	h = h.Clone()
	switch source {
	case "openbnb":
		h, err = enrichOpenBNB(h, m, req)
	case "pricewin":
		if namespace == "opentravel" {
			h, err = enrichOpenTravel(h, m, req)
		}
		// Booking's detail envelope is intentionally retained in source_details.
		// Without a published room schema, do not invent normalized room facts.
	}
	if err != nil {
		return h, err
	}
	if source == "ghotels" {
		rows, err := requireArray(m, "results")
		if err != nil || len(rows) == 0 {
			return h, models.ErrParseFailed
		}
		detail, ok := mapGHotel(object(rows[0]), req)
		if !ok {
			return h, models.ErrParseFailed
		}
		merged := models.MergeHotelResults([]models.HotelResult{h, detail})
		if len(merged) == 1 {
			h = merged[0]
		} else {
			return h, fmt.Errorf("ghotels detail returned a different property identity")
		}
	}
	retainDetailEnvelope(&h, source, m)
	models.FinalizeHotelResultPriceTrust(&h, "", time.Now(), nil)
	return h, nil
}
