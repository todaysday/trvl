package travelmcp

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/mcpbridge"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

func openBNBSearchArgs(req HotelRequest) map[string]any {
	args := map[string]any{"location": req.Location,
		"adults": req.Adults, "children": len(req.ChildrenAges), "currency": req.Currency, "compact": true}
	if req.CheckIn != "" || req.CheckOut != "" {
		args["checkin"], args["checkout"] = req.CheckIn, req.CheckOut
	}
	if req.PlaceID != "" {
		args["placeId"] = req.PlaceID
	}
	for k, v := range map[string]*float64{
		"ne_lat": req.NELat, "ne_lng": req.NELng, "sw_lat": req.SWLat, "sw_lng": req.SWLng,
		"maxTotalPrice": req.MaxTotalPrice,
	} {
		if v != nil {
			args[k] = *v
		}
	}
	for k, v := range map[string]int{
		"infants": req.Infants, "pets": req.Pets, "minReviewCount": req.MinReviewCount,
		"minBedrooms": req.MinBedrooms, "minBeds": req.MinBeds, "minBathrooms": req.MinBathrooms,
		"dateFlexibilityDays": req.DateFlexibilityDays, "minPartialNights": req.MinPartialNights,
		"maxPartialSearches": req.MaxPartialSearches,
	} {
		if v != 0 {
			args[k] = v
		}
	}
	for k, enabled := range map[string]bool{
		"discoverPartialStays": req.DiscoverPartialStays, "superhost": req.Superhost,
		"instantBook": req.InstantBook, "guestFavorite": req.GuestFavorite,
		"luxe": req.Luxe, "privateBathroom": req.PrivateBathroom,
	} {
		if enabled {
			args[k] = true
		}
	}
	if len(req.HostLanguages) > 0 {
		args["hostLanguages"] = req.HostLanguages
	}
	if req.MinPrice > 0 {
		args["minPrice"] = req.MinPrice
	}
	if req.MaxPrice > 0 {
		args["maxPrice"] = req.MaxPrice
	}
	if amenities := openBNBAmenityFilters(req.Amenities); len(amenities) > 0 {
		args["amenities"] = amenities
	}
	if req.MinRating > 0 && req.MinRating <= 10 {
		args["minRating"] = req.MinRating / 2
	}
	switch req.PropertyType {
	case "house", "apartment", "guesthouse", "hotel", "cabin", "villa":
		args["buildingType"] = req.PropertyType
	case "entire_apartment":
		args["buildingType"], args["propertyType"] = "apartment", "entire_home"
	case "private_room", "shared_room", "hotel_room", "entire_home":
		args["propertyType"] = req.PropertyType
	}
	switch req.RoomType {
	case "private_room", "shared_room", "hotel_room", "entire_home":
		args["propertyType"] = req.RoomType
	}
	// OpenBNB sorts fetched cards locally after pagination. A display
	// limit must not stop discovery before the best cards are fetched.
	// An explicit cursor alone asks for one page. The fork requires
	// targetResults whenever maxPages is supplied.
	if req.Cursor != "" {
		args["cursor"] = req.Cursor
	}
	if req.Cursor == "" || req.TargetResults > 0 {
		pages, target := req.MaxPages, req.TargetResults
		if pages <= 0 {
			pages = 5
		}
		if target <= 0 {
			target = 100
		}
		args["targetResults"], args["maxPages"] = min(target, 100), min(pages, 5)
	}
	switch sort := strings.ToLower(strings.TrimSpace(req.Sort)); sort {
	case "", "price", "cheapest", "nightly_price":
		args["sortBy"], args["sortOrder"] = "nightly_price", "asc"
	case "total_price":
		args["sortBy"], args["sortOrder"] = sort, "asc"
	case "expensive":
		args["sortBy"], args["sortOrder"] = "nightly_price", "desc"
	case "rating", "review_count", "nights_covered":
		args["sortBy"], args["sortOrder"] = sort, "desc"
	default:
		args["sortBy"] = "recommended"
	}
	if req.SortOrder != "" && args["sortBy"] != "recommended" {
		args["sortOrder"] = req.SortOrder
	}
	return args
}

func searchOpenBNB(ctx context.Context, client *mcpbridge.Client, req HotelRequest) ([]models.HotelResult, *models.HotelSearchMetadata, error) {
	r, err := client.Call(ctx, "airbnb_search", openBNBSearchArgs(req))
	if err != nil {
		return nil, nil, err
	}
	m, err := payload(r)
	if err != nil {
		return nil, nil, err
	}
	rows, err := requireArray(m, "searchResults")
	if err != nil {
		return nil, nil, err
	}
	meta := &models.HotelSearchMetadata{Metadata: openBNBMetadata(m, req.Cursor)}
	var hotels []models.HotelResult
	for _, row := range rows {
		h, ok := mapOpenBNB(object(row), req)
		if !ok {
			continue
		}
		switch h.Sources[0].Availability {
		case "partial_stay", "alternative_dates", "suggested_dates":
			meta.Alternatives = append(meta.Alternatives, h)
		default:
			hotels = append(hotels, h)
		}
	}
	parsed := len(hotels) + len(meta.Alternatives)
	if len(meta.Alternatives) == 0 && len(meta.Metadata) == 0 {
		meta = nil
	}
	return hotels, meta, openBNBCoverageError(m, len(rows), parsed)
}

func openBNBCoverageError(m map[string]any, raw, parsed int) error {
	if pagination := object(m["autoPagination"]); len(pagination) > 0 {
		if text(pagination, "nextCursor") != "" && text(pagination, "stopReason") == "target_reached" {
			return fmt.Errorf("OpenBNB reached its result target with more pages available; ranked only the fetched pages")
		}
		switch text(pagination, "stopReason") {
		case "page_failed", "time_limit", "page_limit", "repeated_cursor", "cursor_unrecognized":
			return fmt.Errorf("OpenBNB pagination incomplete: %s", text(pagination, "stopReason"))
		}
		if pagination["error"] != nil && pagination["error"] != "" {
			return fmt.Errorf("OpenBNB pagination incomplete")
		}
	}
	if discovery := object(m["partialStayDiscovery"]); number(discovery["failedSearches"]) > 0 || number(discovery["skippedSearches"]) > 0 {
		return fmt.Errorf("OpenBNB could not check all planned shorter stays")
	}
	if number(object(m["parseDiagnostics"])["skippedMalformedListings"]) > 0 {
		return fmt.Errorf("OpenBNB skipped malformed listings; results are partial")
	}
	return checkArrayParse(raw, parsed)
}

// openBNBAmenityFilters forwards only filters supported by the Airbnb connector.
func openBNBAmenityFilters(requested []string) []string {
	return sources.AmenityValues("openbnb", requested)
}

// Use only the dates of this offer. OpenBNB can return a shorter stay or
// both a displayed nightly rate and a stay total which differ due to fees.
func completeHotelOffer(q *models.PriceSource, scope string, nightly, total float64) {
	q.PriceScope = scope
	q.NightlyPrice, q.TotalPrice = nightly, total
	if q.Availability != "date_mismatch" {
		q.NightlyPrice, q.TotalPrice, q.PriceDerived = models.CompleteRoomPrices(nightly, total, q.PriceBasis, "", q.CheckIn, q.CheckOut)
	}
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
	q.Infants, q.Pets = req.Infants, req.Pets
	q.CheckIn, q.CheckOut = text(pricing, "checkin"), text(pricing, "checkout")
	q.Availability = first(text(availability, "matchType"), "unknown")
	q.AvailabilityLabel = text(availability, "label")
	q.CoveredRequestedNights = optionalInt(availability["coveredRequestedNights"])
	q.SourceRefs = []models.SourceRef{sourceRef("openbnb", "airbnb", id, u)}
	taxes, fees := boolean(pricing["taxesIncluded"]), boolean(pricing["feesIncluded"])
	if taxes != nil && fees != nil {
		q.TaxesFeesIncluded = ptr(*taxes && *fees)
	}
	q.Warnings = stringsList(pricing["notes"])
	if q.CheckIn != req.CheckIn || q.CheckOut != req.CheckOut || q.Availability != "exact_dates" {
		q.Warnings = append(q.Warnings, "quote_does_not_confirm_full_requested_stay")
	}
	// A date label never overrides an inconsistent or undated price.
	if consistent := boolean(pricing["datesMatchPrice"]); consistent != nil && !*consistent {
		return models.HotelResult{}, false
	}
	switch q.Availability {
	case "exact_dates":
		if q.CheckIn != req.CheckIn || q.CheckOut != req.CheckOut {
			return models.HotelResult{}, false
		}
	case "partial_stay", "alternative_dates", "suggested_dates":
		in, errIn := time.Parse(time.DateOnly, q.CheckIn)
		out, errOut := time.Parse(time.DateOnly, q.CheckOut)
		if errIn != nil || errOut != nil || !out.After(in) || (q.CheckIn == req.CheckIn && q.CheckOut == req.CheckOut) {
			return models.HotelResult{}, false
		}
	default:
		q.Availability = "unknown_dates"
	}
	completeHotelOffer(&q, "entire_party", number(pricing["displayedNightlyRate"]), number(pricing["stayTotal"]))
	h := models.HotelResult{Name: name, HotelID: id, BookingURL: u,
		NightlyPrice: q.NightlyPrice, TotalPrice: q.TotalPrice, PriceScope: q.PriceScope, PriceDerived: q.PriceDerived,
		Lat: number(m["latitude"]), Lon: number(m["longitude"]), Price: q.Price, Currency: q.Currency,
		PriceBasis: q.PriceBasis, PriceConfidence: q.PriceConfidence, HeadlineProvider: "openbnb", Sources: []models.PriceSource{q}, SourceRefs: q.SourceRefs,
		Rating: number(m["rating"]), RatingScale: 5, ReviewCount: int(number(m["reviewCount"])), Description: text(m, "layout"), PriceWarnings: q.Warnings}
	images := photoURLs(m["photos"])
	if len(images) > 0 {
		h.ImageURL = images[0]
	}
	detail := facts("openbnb", m, h.Rating, 5, h.ReviewCount, images, nil)
	// The fork distinguishes an explicitly new listing from an unknown count.
	detail.ReviewCount = optionalInt(m["reviewCount"])
	match := object(m["amenityMatch"])
	detail.RelaxedAmenities = stringsList(match["relaxed"])
	detail.AmenityMatchStatus = text(match, "status")
	h.SourceDetails = []models.HotelSourceDetails{detail}
	return h, true
}

func searchGHotels(ctx context.Context, client *mcpbridge.Client, req HotelRequest) ([]models.HotelResult, error) {
	args := map[string]any{"query": req.Location, "check_in": req.CheckIn, "check_out": req.CheckOut,
		"adults": req.Adults, "children": len(req.ChildrenAges), "child_ages": req.ChildrenAges, "currency": req.Currency, "max_results": nil}
	// Explicit null disables the Python wrapper's local result slice.
	// Filtering, deduplication and final truncation belong to the caller.
	// For one fixed stay, ascending nightly and total costs have the same
	// ranking. Unsupported directions are sorted locally after discovery.
	direction := strings.ToLower(strings.TrimSpace(req.SortOrder))
	args["sort_by"] = "RELEVANCE"
	switch strings.ToLower(strings.TrimSpace(req.Sort)) {
	case "", "price", "cheapest", "nightly_price", "total_price":
		if direction != "desc" {
			args["sort_by"] = "LOWEST_PRICE"
		}
	case "rating":
		if direction != "asc" {
			args["sort_by"] = "HIGHEST_RATING"
		}
	case "review_count":
		if direction != "asc" {
			args["sort_by"] = "MOST_REVIEWED"
		}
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
	if len(req.Brands) != 0 {
		args["brands"] = req.Brands
	}
	if req.SpecialOffers {
		args["special_offers"] = true
	}
	if req.EcoCertified {
		args["eco_certified"] = true
	}
	if req.RefundableRequired {
		args["free_cancellation"] = true
	}
	if req.MinPrice > 0 {
		args["price_min"] = int(req.MinPrice)
	}
	if req.MaxPrice > 0 {
		args["price_max"] = int(math.Ceil(req.MaxPrice))
	}
	if codes := sources.AmenityValues("ghotels", req.Amenities); len(codes) > 0 {
		args["amenities"] = codes
	}
	// The public scale is 0–10. Never round a provider floor up and lose valid results.
	for _, floor := range []float64{4.5, 4, 3.5} {
		if req.MinRating >= 2*floor {
			args["min_guest_rating"] = floor
			break
		}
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
	// PriceSnapshot.amount has no unit guarantee. Only provider room rates
	// in ghotels' detail parser explicitly represent a price per night.
	if q.Price > 0 {
		q.Warnings = append(q.Warnings, "ghotels_display_price_unit_unverified")
	}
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
			completeHotelOffer(&p, "per_room", p.Price, 0)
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
				Price: p.Price, NightlyPrice: p.NightlyPrice, TotalPrice: p.TotalPrice, PriceScope: p.PriceScope, PriceDerived: p.PriceDerived, Currency: p.Currency, PriceBasis: p.PriceBasis, PriceConfidence: "unverified",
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
			valid = ref.Namespace == combinedHotelNamespace || ref.Namespace == "search_name"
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
	if source == "openbnb" {
		params["infants"], params["pets"] = req.Infants, req.Pets
	}
	if namespace == combinedHotelNamespace {
		params["name"] = h.Name
	}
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
