package travelmcp

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"strconv"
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
	var hotels []models.HotelResult
	meta := &models.HotelSearchMetadata{}
	seen := map[string]int{}
	alternativeSeen := map[string]int{}
	var coverage error
	pagesTotal, resultsTotal := 0, 0
	read := func(query HotelRequest) (int, bool) {
		pages := 0
		cursors := map[string]bool{query.Cursor: true}
		for {
			if (req.MaxPages > 0 && pagesTotal >= req.MaxPages) || (req.TargetResults > 0 && resultsTotal >= req.TargetResults) {
				coverage = fmt.Errorf("OpenBNB pagination incomplete: explicit limit")
				return pages, false
			}
			if req.MaxPages > 0 {
				query.MaxPages = min(5, req.MaxPages-pagesTotal)
			}
			if req.TargetResults > 0 {
				query.TargetResults = min(100, req.TargetResults-resultsTotal)
			}
			if query.Cursor != "" && req.Cursor == "" && query.TargetResults == 0 {
				query.TargetResults = 100
			}
			r, err := client.Call(ctx, "airbnb_search", openBNBSearchArgs(query))
			if err != nil {
				coverage = err
				return pages, false
			}
			m, err := payload(r)
			if err != nil {
				coverage = err
				return pages, false
			}
			rows, err := requireArray(m, "searchResults")
			if err != nil {
				coverage = err
				return pages, false
			}
			batchPages := int(number(object(m["autoPagination"])["pagesFetched"]))
			if batchPages < 1 {
				batchPages = 1
			}
			pages += batchPages
			pagesTotal += batchPages

			meta.Metadata = openBNBMetadata(m, query.Cursor)
			parsed := 0
			for _, row := range rows {
				h, ok := mapOpenBNB(object(row), query)
				if !ok {
					continue
				}
				parsed++
				switch h.Sources[0].Availability {
				case "partial_stay", "alternative_dates", "suggested_dates":
					mergeOpenBNB(&meta.Alternatives, alternativeSeen, h)
				default:
					mergeOpenBNB(&hotels, seen, h)
				}
			}
			resultsTotal = len(seen) + len(alternativeSeen)
			next := openBNBNextCursor(m, query.Cursor)
			auto := object(m["autoPagination"])
			reason := text(auto, "stopReason")
			// Batch and target stops are resumable only with a provider cursor.
			if reason == "page_limit" || reason == "target_reached" {
				if err := checkArrayParse(len(rows), parsed); err != nil {
					coverage = err
					return pages, false
				}
				if number(object(m["partialStayDiscovery"])["failedSearches"]) > 0 || number(object(m["partialStayDiscovery"])["skippedSearches"]) > 0 || number(object(m["parseDiagnostics"])["skippedMalformedListings"]) > 0 || (auto["error"] != nil && auto["error"] != "") {
					coverage = fmt.Errorf("OpenBNB pagination incomplete")
					return pages, false
				}
				if next == "" {
					coverage = fmt.Errorf("OpenBNB pagination incomplete: missing cursor")
					return pages, false
				}
			} else if err := openBNBCoverageError(m, len(rows), parsed); err != nil {
				coverage = err
				return pages, false
			}
			if next == "" {
				return pages, true
			}
			if cursors[next] {
				coverage = fmt.Errorf("OpenBNB pagination incomplete: repeated cursor")
				return pages, false
			}
			if req.Cursor != "" || (req.MaxPages > 0 && pagesTotal >= req.MaxPages) || (req.TargetResults > 0 && resultsTotal >= req.TargetResults) {
				if req.Cursor == "" {
					coverage = fmt.Errorf("OpenBNB pagination incomplete: explicit limit")
				}
				return pages, false
			}
			cursors[next] = true
			query.Cursor = next
		}
	}
	widePages, complete := read(req)
	if complete && widePages >= 15 && req.MaxPrice > 0 && ((req.MaxPages > 0 && pagesTotal >= req.MaxPages) || (req.TargetResults > 0 && resultsTotal >= req.TargetResults)) {
		coverage = fmt.Errorf("OpenBNB pagination incomplete: explicit limit")
		complete = false
	}
	if complete && widePages >= 15 && req.MaxPrice > 0 {
		low, okLow := new(big.Rat).SetString(strconv.FormatFloat(req.MinPrice, 'f', -1, 64))
		high, okHigh := new(big.Rat).SetString(strconv.FormatFloat(req.MaxPrice, 'f', -1, 64))
		two := big.NewRat(2, 1)
		if !okLow || !okHigh || new(big.Rat).Sub(high, low).Cmp(two) <= 0 {
			coverage = fmt.Errorf("OpenBNB price interval may have incomplete coverage")
		} else {
			for start := new(big.Rat).Set(low); start.Cmp(high) < 0; {
				end := new(big.Rat).Add(start, two)
				if end.Cmp(high) > 0 {
					end.Set(high)
				}
				query := req
				query.MinPrice, _ = start.Float64()
				query.MaxPrice, _ = end.Float64()
				count, done := read(query)
				if !done {
					break
				}
				if count >= 15 {
					coverage = fmt.Errorf("OpenBNB price interval may have incomplete coverage")
				}
				start = end
			}
		}
	}
	if len(meta.Alternatives) == 0 && len(meta.Metadata) == 0 {
		meta = nil
	}
	return hotels, meta, coverage
}

// Preserve distinct quotes for each listing while discarding repeated cards.
func mergeOpenBNB(rows *[]models.HotelResult, seen map[string]int, h models.HotelResult) {
	key := h.HotelID + "|" + h.Sources[0].Availability + "|" + h.Sources[0].CheckIn + "|" + h.Sources[0].CheckOut
	if index, ok := seen[key]; ok {
		for _, offer := range (*rows)[index].Sources {
			offer.RetrievedAt = time.Time{}
			newOffer := h.Sources[0]
			newOffer.RetrievedAt = time.Time{}
			a, _ := json.Marshal(offer)
			b, _ := json.Marshal(newOffer)
			if string(a) == string(b) {
				return
			}
		}
		(*rows)[index].Sources = append((*rows)[index].Sources, h.Sources...)
		return
	}
	seen[key] = len(*rows)
	*rows = append(*rows, h)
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
	q.ChargeStatus, q.TaxesFeesIncluded = openBNBCharges(pricing)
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
	retainDetailEnvelope(&h, source, m)
	models.FinalizeHotelResultPriceTrust(&h, "", time.Now(), nil)
	return h, nil
}
