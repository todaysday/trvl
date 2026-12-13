package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

var fetchHotelAmenitiesFunc = hotels.FetchHotelAmenities
var getRoomAvailabilityWithOptsFunc = hotels.GetRoomAvailabilityWithOpts
var searchHotelByNameFunc = hotels.SearchHotelByName

type hotelWithDetails struct {
	models.HotelResult
	hotelDetailsFields
	RoomTypes []hotels.RoomType `json:"room_types,omitempty"`
	// checkedAt lets a budget cut rebuild offers with their original timestamp.
	checkedAt time.Time
}

// Combine the nullable hotel price with the enriched fields. Embedding
// HotelResult alone would promote its marshaler and hide the room details.
func (h hotelWithDetails) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		models.HotelJSON
		hotelDetailsFields
		RoomTypes []hotels.RoomType `json:"room_types,omitempty"`
	}{h.HotelResult.JSONFields(), h.hotelDetailsFields, h.RoomTypes})
}

type hotelDetailsFields struct {
	VerifiedRate        *hotelVerifiedRate          `json:"verified_rate,omitempty"`
	AccommodationOffers []models.AccommodationOffer `json:"accommodation_offers,omitempty"`
	DetailErrors        []hotelDetailError          `json:"detail_errors,omitempty"`
	// RoomsOmitted counts rooms the 50 KB reply budget left out of this hotel.
	RoomsOmitted int `json:"rooms_omitted,omitempty"`
}

type hotelVerifiedRate struct {
	Source             string    `json:"source,omitempty"`
	RateID             string    `json:"rate_id,omitempty"`
	Provider           string    `json:"provider,omitempty"`
	RoomName           string    `json:"room_name,omitempty"`
	Price              float64   `json:"price"`
	NightlyPrice       float64   `json:"nightly_price,omitempty"`
	TotalPrice         float64   `json:"total_price,omitempty"`
	PriceScope         string    `json:"price_scope,omitempty"`
	PriceDerived       string    `json:"price_derived,omitempty"`
	TaxesAndFees       float64   `json:"taxes_and_fees,omitempty"`
	TaxesFeesIncluded  *bool     `json:"taxes_fees_included,omitempty"`
	Currency           string    `json:"currency"`
	BookingURL         string    `json:"booking_url,omitempty"`
	PriceBasis         string    `json:"price_basis"`
	PriceConfidence    string    `json:"price_confidence"`
	RetrievedAt        time.Time `json:"retrieved_at"`
	Freshness          string    `json:"freshness"`
	CancellationPolicy string    `json:"cancellation_policy,omitempty"`
	Board              string    `json:"board,omitempty"`
	BreakfastIncluded  *bool     `json:"breakfast_included,omitempty"`
	Refundable         *bool     `json:"refundable,omitempty"`
	FreeCancellation   *bool     `json:"free_cancellation,omitempty"`
}

type hotelDetailError struct {
	Scope   string `json:"scope"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

type hotelDetailsSearchResponse struct {
	searchMetadata   *models.HotelSearchMetadata
	Success          bool                    `json:"success"`
	Count            int                     `json:"count"`
	TotalAvailable   int                     `json:"total_available,omitempty"`
	Hotels           []hotelWithDetails      `json:"hotels"`
	ProviderStatuses []models.ProviderStatus `json:"provider_statuses,omitempty"`
	Completeness     models.Completeness     `json:"completeness,omitempty"`
	Suggestions      []Suggestion            `json:"suggestions,omitempty"`
	MaxDistanceKm    float64                 `json:"max_distance_km,omitempty"`
	UnpricedOmitted  int                     `json:"unpriced_omitted,omitempty"`
	FartherOmitted   int                     `json:"farther_omitted,omitempty"`
	MonthlyOmitted   int                     `json:"monthly_omitted,omitempty"`
	// BudgetOmitted counts hotels the 50 KB reply budget left out.
	BudgetOmitted int    `json:"budget_omitted,omitempty"`
	Error         string `json:"error,omitempty"`
}

func searchHotelsWithDetailsTool() ToolDef {
	props := hotelSearchInputProperties()
	props["max_hotels"] = Property{Type: "integer", Description: "Number of top hotels to enrich with room and amenity details (default 3, max 5). Monthly listings have a separate display cap of the same size."}
	props["include_rooms"] = Property{Type: "boolean", Description: "Fetch room-level availability and rates for each top hotel (default: true)"}
	props["include_amenities"] = Property{Type: "boolean", Description: "Fetch full property amenity details for each top hotel (default: true)"}

	return ToolDef{
		Name:        "search_hotels_with_details",
		Title:       "Search Hotels With Details",
		Description: "Search hotels, then enrich the top matches with room-level availability and property amenities in one call. Use this to verify shortlisted hotels before final recommendations, because raw search_hotels prices can be lead-in rates rather than checkout-final quotes. Compare rooms, rates, Booking.com detail data, amenities, cancellation, board, taxes/fees, and total_price when exposed instead of making separate search_hotels and hotel_rooms calls. Detail enrichment is best-effort per hotel: partial failures are reported in detail_errors without failing the full search.",
		InputSchema: InputSchema{
			Type:       "object",
			Properties: props,
			Required:   []string{"location", "check_in", "check_out"},
		},
		OutputSchema: hotelDetailsSearchOutputSchema(),
		Annotations: &ToolAnnotations{
			Title:          "Search Hotels With Details",
			ReadOnlyHint:   true,
			IdempotentHint: true,
			OpenWorldHint:  true,
		},
	}
}

func hotelDetailsSearchOutputSchema() interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"success":          schemaBool(),
			"count":            schemaIntDesc("Hotels in this response; budget_omitted counts the hotels the 50 KB result budget left out."),
			"total_available":  schemaInt(),
			"max_distance_km":  schemaNumDesc("Distance cap applied around the city centre (25 by default; absent when none applied)."),
			"monthly_omitted":  schemaIntDesc("Monthly rentals left out: their prices are monthly rents, not nightly rates. Searches from 22 nights also consider a full calendar month when the listing minimum allows it."),
			"unpriced_omitted": schemaIntDesc("Hotels excluded because a requested nightly price limit requires a usable rate."),
			"farther_omitted":  schemaIntDesc("Hotels trvl left out for being farther than max_distance_km. Below 25 km Google is also asked for that radius and withholds farther hotels itself, so the count then covers only what trvl removed."),
			"budget_omitted":   budgetOmittedSchema(),
			"hotels": schemaArray(map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"name":                 schemaString(),
					"hotel_id":             schemaString(),
					"rating":               schemaNum(),
					"review_count":         schemaInt(),
					"stars":                schemaInt(),
					"price":                hotelPriceSchema(),
					"currency":             schemaString(),
					"address":              schemaString(),
					"property_type":        schemaStringDesc("Inferred lodging type: hotel, hostel, apartment, vacation_rental, resort, bnb, villa, or unknown."),
					"booking_url":          schemaString(),
					"amenities":            schemaStringArray(),
					"eco_certified":        schemaBool(),
					"price_basis":          schemaStringDesc("Basis for primary search price: lead_in, room_nightly, room_total, or tax_inclusive_total, or monthly (rent for a month, considered from 22 requested nights)."),
					"monthly_option":       monthlyOptionSchema(),
					"nightly_equivalent":   schemaNumDesc("Monthly rentals: approximate figure, monthly rent x 12 / 365, given only where the provider charges part-months by the day. Not a nightly rate."),
					"monthly_billing":      schemaStringDesc("Monthly rentals: how a part-month is charged: prorated_daily, per_listing (the listing picks daily, fortnightly or whole-month), or not_stated."),
					"min_stay_nights":      schemaIntDesc("Monthly rentals: the listing's minimum stay in nights, when it publishes one."),
					"min_stay_months":      schemaIntDesc("Monthly rentals: the listing's minimum stay in months, when it publishes one."),
					"price_confidence":     schemaStringDesc("Confidence for primary search price: unverified, room_level, or verified."),
					"retrieved_at":         schemaStringDesc("Time trvl retrieved the primary search price."),
					"freshness":            schemaStringDesc("Freshness class for primary search price: live, recent, or stale."),
					"price_warnings":       schemaStringArray(),
					"savings":              schemaNumDesc("Price savings vs most expensive source"),
					"cheapest_source":      schemaStringDesc("Provider with lowest price"),
					"headline_provider":    schemaStringDesc("Provider whose quote is the headline price (the most trusted one; cheapest_source can name a cheaper lead-in)."),
					"price_provenance":     schemaStringDesc("unavailable when no source carries a usable price; absent otherwise."),
					"verified_rate":        hotelVerifiedRateSchema(),
					"accommodation_offers": schemaArray(accommodationOfferSchema()),
					"room_types":           schemaArray(hotelRoomTypeSchema()),
					"rooms_omitted":        schemaIntDesc("Rooms the 50 KB result budget left out of this hotel; the priciest go first. hotel_rooms lists them all for one hotel."),
					"detail_errors":        hotelDetailErrorsSchema(),
					"sources": schemaArray(map[string]interface{}{
						"type": "object",
						"properties": map[string]interface{}{
							"provider":         schemaString(),
							"seller":           schemaStringDesc("Party offering this quote when it is not the provider that fetched it, e.g. Hotels.com in Google's partner list."),
							"price":            hotelPriceSchema(),
							"warnings":         schemaStringArray(),
							"price_provenance": schemaStringDesc("unavailable for listings without a quote."),
							"max_price":        schemaNum(),
							"currency":         schemaString(),
							"room_count":       schemaInt(),
							"booking_url":      schemaString(),
							"price_basis":      schemaString(),
							"price_confidence": schemaString(),
							"retrieved_at":     schemaString(),
							"freshness":        schemaString(),
						},
					}),
				},
			}),
			"completeness": schemaObject(),
			"suggestions": schemaArray(map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"action":      schemaString(),
					"description": schemaString(),
					"params":      schemaObject(),
				},
			}),
			"provider_statuses": schemaArrayDesc("Per-provider outcome (Google Hotels / Trivago / Booking / Airbnb / Hostelworld / configured providers). Status may be checked_hit, checked_no_hit, timeout, failed, skipped, disabled, or circuit_broken.", map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"id":            schemaString(),
					"name":          schemaString(),
					"status":        schemaString(),
					"results":       schemaInt(),
					"error":         schemaString(),
					"fix_hint":      schemaString(),
					"fix_hint_code": schemaString(),
					"reason":        schemaString(),
				},
			}),
			"error": schemaString(),
		},
		"required": []string{"success", "count"},
	}
}

func hotelRoomTypeSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"name":                schemaString(),
			"price":               hotelPriceSchema(),
			"price_basis":         schemaString(),
			"price_confidence":    schemaString(),
			"price_scope":         schemaStringDesc("Party covered by these amounts when known. Values include per_room, entire_party and per_person."),
			"price_derived":       schemaStringDesc("The field estimated from the other price and dated stay length, either nightly_price or total_price. A derived amount does not confirm taxes or checkout terms."),
			"nightly_price":       schemaNumDesc("Nightly amount or average across the stay in the same currency and scope."),
			"total_price":         schemaNumDesc("Amount for the dated stay, including estimates marked by price_derived."),
			"taxes_and_fees":      schemaNumDesc("Tax and fee amount when exposed separately by the provider."),
			"taxes_fees_included": schemaBoolDesc("Whether taxes and fees are included in the exposed price when known."),
			"currency":            schemaString(),
			"provider":            schemaString(),
			"provider_url":        schemaString(),
			"rate_id":             schemaString(),
			"rate_plan_name":      schemaString(),
			"match_confidence":    schemaStringDesc("exact_room_match, similar_room_match, or property_level_only."),
			"max_guests":          schemaInt(),
			"bed_type":            schemaString(),
			"size_m2":             schemaNum(),
			"description":         schemaString(),
			"amenities":           schemaStringArray(),
			"cancellation_policy": schemaStringDesc("Normalized cancellation label such as free_cancellation, refundable, or non_refundable."),
			"refundable":          schemaBoolDesc("Whether the room rate is refundable when known."),
			"free_cancellation":   schemaBoolDesc("Whether the room rate has free cancellation when known."),
			"board":               schemaStringDesc("Normalized meal plan such as room_only, breakfast_included, half_board, full_board, or all_inclusive."),
			"breakfast_included":  schemaBoolDesc("Whether breakfast is included when known."),
			"inventory_options":   schemaArray(roomInventoryQuoteSchema()),
		},
		"required": []string{"name", "price", "currency"},
	}
}

func hotelVerifiedRateSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"source":              schemaStringDesc("Acquisition channel for the selected rate."),
			"rate_id":             schemaStringDesc("The seller's opaque rate identifier."),
			"provider":            schemaString(),
			"room_name":           schemaString(),
			"price":               schemaNumDesc("Amount in the quoted unit. See nightly_price and total_price for the two views."),
			"price_scope":         schemaStringDesc("Party covered by these amounts when known. Values include per_room, entire_party and per_person."),
			"price_derived":       schemaStringDesc("The field estimated from the other price and dated stay length, either nightly_price or total_price. A derived amount does not confirm taxes or checkout terms."),
			"nightly_price":       schemaNumDesc("Nightly amount or average across the stay in the same currency and scope."),
			"total_price":         schemaNumDesc("Amount for the dated stay, including estimates marked by price_derived."),
			"taxes_and_fees":      schemaNumDesc("Tax and fee amount when exposed separately by the provider."),
			"taxes_fees_included": schemaBoolDesc("Whether taxes and fees are included in the exposed price when known."),
			"currency":            schemaString(),
			"booking_url":         schemaString(),
			"price_basis":         schemaStringDesc("room_nightly, room_total, or tax_inclusive_total."),
			"price_confidence":    schemaStringDesc("room_level or verified."),
			"retrieved_at":        schemaStringDesc("Time trvl retrieved this room-level rate."),
			"freshness":           schemaStringDesc("Freshness class for this room-level rate."),
			"cancellation_policy": schemaString(),
			"board":               schemaString(),
			"breakfast_included":  schemaBoolDesc("Whether breakfast is included when known."),
			"refundable":          schemaBoolDesc("Whether the selected room rate is refundable when known."),
			"free_cancellation":   schemaBoolDesc("Whether free cancellation is available when known."),
		},
		"required": []string{"price", "currency", "price_basis", "price_confidence", "retrieved_at", "freshness"},
	}
}

func stayChargeStatusSchema() map[string]interface{} {
	return map[string]interface{}{"type": "object", "properties": map[string]interface{}{
		"taxes":          schemaStringDesc("Tax inclusion in this quote. One of included, excluded or unknown."),
		"fees":           schemaStringDesc("Fee inclusion in this quote. One of included, excluded or unknown."),
		"taxes_evidence": schemaString(), "fees_evidence": schemaString(),
		"total_source": schemaStringDesc("Origin of the stay total, such as breakdown or display."),
		"approximate":  schemaBoolDesc("A rounded or otherwise approximate stay total cannot confirm final cost."),
	}}
}

func accommodationOfferSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"property_name":      schemaString(),
			"property_id":        schemaString(),
			"offer_id":           schemaString(),
			"accommodation_type": schemaStringDesc("Matched lodging type such as hotel_room, entire_apartment, private_room, shared_room, hostel_bed, or villa."),
			"room_name":          schemaString(),
			"rate_id":            schemaString(), "source": schemaStringDesc("Acquisition channel. The provider field identifies the seller."),
			"provider":               schemaString(),
			"provider_url":           schemaString(),
			"occupancy_adults":       schemaInt(),
			"occupancy_children":     schemaArray(map[string]interface{}{"type": "integer"}),
			"rooms":                  schemaInt(),
			"bedrooms":               schemaInt(),
			"bathrooms":              schemaInt(),
			"beds":                   schemaInt(),
			"amenities":              schemaStringArray(),
			"occupancy_matched":      schemaBoolDesc("Whether this offer can host the requested adults/children/rooms when known."),
			"criteria_matched":       schemaBoolDesc("Whether all required user criteria are present and known."),
			"booking_ready":          schemaBoolDesc("Whether this is a real room-level offer suitable for booking decisions."),
			"final_trip_cost_ready":  schemaBoolDesc("Whether total price and tax/fee status are known enough for final trip totals."),
			"missing_criteria":       schemaStringArrayDesc("Criteria known to be absent from this offer."),
			"unknown_criteria":       schemaStringArrayDesc("Criteria the provider did not expose, so the offer should not be treated as matching."),
			"lead_in_price":          schemaNumDesc("Advertised price without a confirmed night or stay unit."),
			"price_scope":            schemaStringDesc("Party covered by these amounts when known. Values include per_room, entire_party and per_person."),
			"price_derived":          schemaStringDesc("The field estimated from the other price and dated stay length, either nightly_price or total_price. A derived amount does not confirm taxes or checkout terms."),
			"nightly_price":          schemaNum(),
			"total_price":            schemaNum(),
			"taxes_and_fees":         schemaNum(),
			"taxes_fees_included":    schemaBoolDesc("Whether taxes and fees are included in total_price when known."),
			"charge_status":          stayChargeStatusSchema(),
			"currency":               schemaString(),
			"price_basis":            schemaStringDesc("room_nightly, room_total, tax_inclusive_total, or lead_in."),
			"price_confidence":       schemaStringDesc("room_level, verified, or unverified."),
			"checked_at":             schemaStringDesc("Time trvl checked this room-level rate."),
			"expires_at":             schemaString(),
			"freshness":              schemaStringDesc("Freshness class: live, recent, or stale."),
			"cancellation_policy":    schemaString(),
			"refundable":             schemaBoolDesc("Whether the rate is refundable when known."),
			"free_cancellation":      schemaBoolDesc("Whether the rate has free cancellation when known."),
			"booking_order_hint":     schemaStringDesc("flights_first_ok, accommodation_first, needs_refundability_check, or needs_price_verification."),
			"board":                  schemaString(),
			"breakfast_included":     schemaBoolDesc("Whether breakfast is included when known."),
			"inventory_completeness": schemaStringDesc("single_provider, multi_provider_exact, multi_provider_mixed, property_level_only, or no_provider_inventory."),
			"inventory_options":      schemaArray(roomInventoryQuoteSchema()),
			"warnings":               schemaStringArray(),
		},
	}
}

func roomInventoryQuoteSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"source":              schemaStringDesc("Acquisition channel. The provider field identifies the seller."),
			"provider":            schemaString(),
			"provider_room_name":  schemaString(),
			"provider_rate_name":  schemaString(),
			"provider_url":        schemaString(),
			"rate_id":             schemaString(),
			"match_confidence":    schemaStringDesc("exact_room_match, similar_room_match, or property_level_only."),
			"lead_in_price":       schemaNumDesc("Advertised price without a confirmed night or stay unit."),
			"price_scope":         schemaStringDesc("Party covered by these amounts when known. Values include per_room, entire_party and per_person."),
			"price_derived":       schemaStringDesc("The field estimated from the other price and dated stay length, either nightly_price or total_price. A derived amount does not confirm taxes or checkout terms."),
			"nightly_price":       schemaNum(),
			"total_price":         schemaNum(),
			"taxes_and_fees":      schemaNum(),
			"taxes_fees_included": schemaBoolDesc("Whether taxes and fees are included in total_price when known."),
			"charge_status":       stayChargeStatusSchema(),
			"currency":            schemaString(),
			"refundable":          schemaBoolDesc("Whether the provider rate is refundable when known."),
			"free_cancellation":   schemaBoolDesc("Whether the provider rate has free cancellation when known."),
			"cancellation_policy": schemaString(),
			"board":               schemaString(),
			"breakfast_included":  schemaBoolDesc("Whether breakfast is included when known."),
			"occupancy_adults":    schemaInt(),
			"occupancy_children":  schemaArray(map[string]interface{}{"type": "integer"}),
			"rooms":               schemaInt(),
			"price_basis":         schemaString(),
			"price_confidence":    schemaString(),
			"checked_at":          schemaString(),
			"expires_at":          schemaString(),
			"freshness":           schemaString(),
			"warnings":            schemaStringArray(),
		},
	}
}

func hotelDetailErrorsSchema() map[string]interface{} {
	return schemaArray(map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"scope":   schemaStringDesc("Detail fetch area: hotel, amenities, or rooms."),
			"code":    schemaStringDesc("Stable machine-readable error code."),
			"message": schemaStringDesc("Human-readable error summary."),
		},
		"required": []string{"scope", "code", "message"},
	})
}

func handleSearchHotelsWithDetails(ctx context.Context, args map[string]any, elicit ElicitFunc, sampling SamplingFunc, progress ProgressFunc) ([]ContentBlock, interface{}, error) {
	var scopeErr error
	ctx, scopeErr = withRequestSources(ctx, args)
	if scopeErr != nil {
		return nil, nil, scopeErr
	}

	req, err := buildHotelSearchRequest(args)
	if err != nil {
		return nil, nil, err
	}

	note := hotelOfferNote(ctx, offerRegistry.Load(), elicit) // #912: ask before searching
	ctx = hotels.WithHotelSearchCache(ctx)
	result, err := runHotelSearch(ctx, req)
	if err != nil {
		return nil, nil, err
	}

	includeAmenities := argBool(args, "include_amenities", true)
	includeRooms := argBool(args, "include_rooms", true)
	limit := hotelDetailsLimit(argInt(args, "max_hotels", 3), len(result.Hotels))
	need := accommodationNeedFromHotelSearchRequest(req)
	hotelsWithDetails := make([]hotelWithDetails, 0, limit)
	// Preserve discovery order while reserving max_hotels for exact dates.
	checked, monthly := 0, 0
	for _, hotel := range result.Hotels {
		if checked == limit && monthly == limit {
			break
		}
		if isMonthlyRental(hotel) {
			if monthly < limit {
				hotelsWithDetails = append(hotelsWithDetails, hotelWithDetails{HotelResult: hotel})
				monthly++
			}
			continue
		}
		if checked == limit {
			continue
		}
		checked++
		checkedAt := time.Now()
		detailed := hotelWithDetails{HotelResult: hotel, checkedAt: checkedAt}
		searchInventoryRooms := roomTypesFromHotelSearchInventory(hotel, need, checkedAt)
		nativeID := hotels.NativeHotelID(hotel)
		entityKey := hotels.GoogleRoomKey(ctx, hotel, req.Options.Rooms)
		if (nativeID == "" && entityKey == "") || !nativeHotelDetailsSelected(ctx) {
			if includeRooms && len(searchInventoryRooms) > 0 {
				detailed.RoomTypes = searchInventoryRooms
				detailed.AccommodationOffers = accommodationOffersFromRooms(hotel, searchInventoryRooms, need, checkedAt)
				detailed.VerifiedRate = verifiedRateFromOffers(detailed.AccommodationOffers)
			} else {
				detailed.DetailErrors = append(detailed.DetailErrors, hotelDetailError{
					Scope:   "hotel",
					Code:    "missing_hotel_id",
					Message: "no native detail identifier in selected sources; source detail or inventory verification is required",
				})
			}
			hotelsWithDetails = append(hotelsWithDetails, detailed)
			continue
		}
		if includeAmenities && nativeID != "" && sources.Selected(ctx, "google_hotels") {
			amenities, err := fetchHotelAmenitiesFunc(ctx, nativeID)
			if err != nil {
				detailed.DetailErrors = append(detailed.DetailErrors, newHotelDetailError("amenities", "amenities_fetch_failed", err))
			} else if len(amenities) > 0 {
				detailed.Amenities = amenities
			}
		}
		if includeRooms {
			availability, err := getRoomAvailabilityWithOptsFunc(ctx, hotels.RoomSearchOptions{
				HotelID:         nativeID,
				GoogleEntityKey: entityKey,
				CheckIn:         req.CheckIn,
				CheckOut:        req.CheckOut,
				Currency:        req.Options.Currency,
				Guests:          req.Options.Guests,
				ChildrenAges:    req.Options.ChildrenAges,
				Rooms:           req.Options.Rooms,
				BookingURL:      nativeRoomBookingURL(hotel),
				Location:        req.Location,
			})
			if err != nil {
				detailed.DetailErrors = append(detailed.DetailErrors, newHotelDetailError("rooms", "rooms_fetch_failed", err))
			} else if availability != nil {
				searchInventoryRooms = mergeDetailAndSearchInventoryRooms(availability.Rooms, searchInventoryRooms)
			}
			if len(searchInventoryRooms) > 0 {
				detailed.RoomTypes = searchInventoryRooms
				detailed.AccommodationOffers = accommodationOffersFromRooms(hotel, searchInventoryRooms, need, checkedAt)
				detailed.VerifiedRate = verifiedRateFromOffers(detailed.AccommodationOffers)
			}
		}
		hotelsWithDetails = append(hotelsWithDetails, detailed)
	}

	captureHotels(ctx, req, result.Hotels)
	for _, row := range hotelsWithDetails {
		captureSellers(ctx, row.RoomTypes)
	}
	content, structured, err := fitHotelDetailsReply(req, result, need, hotelsWithDetails)
	return withOfferNote(note, content), structured, err
}

func accommodationNeedFromHotelSearchRequest(req hotelSearchRequest) models.AccommodationNeed {
	opts := req.Options
	return models.AccommodationNeed{
		Location:                 req.Location,
		CheckIn:                  req.CheckIn,
		CheckOut:                 req.CheckOut,
		Adults:                   adultsFromGuests(opts.Guests, opts.ChildrenAges),
		ChildrenAges:             append([]int(nil), opts.ChildrenAges...),
		Rooms:                    opts.Rooms,
		AccommodationType:        accommodationTypeFromHotelOptions(opts),
		MinBedrooms:              opts.MinBedrooms,
		MinBathrooms:             opts.MinBathrooms,
		MinBeds:                  opts.MinBeds,
		MinStars:                 opts.Stars,
		RequiredAmenities:        append([]string(nil), opts.Amenities...),
		MaxDistanceKm:            opts.MaxDistanceKm,
		MustHaveKitchen:          opts.MustHaveKitchen,
		MustHaveWifi:             opts.MustHaveWifi,
		MustHaveWorkspace:        opts.MustHaveWorkspace,
		BreakfastRequired:        opts.MealPlan,
		RefundableRequired:       opts.RefundableRequired,
		FreeCancellationRequired: opts.FreeCancellation,
		Currency:                 opts.Currency,
	}
}

func roomTypesFromHotelSearchInventory(hotel models.HotelResult, need models.AccommodationNeed, checkedAt time.Time) []hotels.RoomType {
	rooms := make([]hotels.RoomType, 0, len(hotel.RoomTypes))
	for _, room := range hotel.RoomTypes {
		converted, ok := roomTypeFromSearchRoom(hotel, room, need, checkedAt)
		if ok {
			rooms = append(rooms, converted)
		}
	}
	if len(rooms) > 0 {
		return rooms
	}
	return propertyLevelRoomsFromHotelSources(hotel, need, checkedAt)
}

func roomTypeFromSearchRoom(hotel models.HotelResult, room models.Room, need models.AccommodationNeed, checkedAt time.Time) (hotels.RoomType, bool) {
	room = room.Clone()
	room.CompletePriceUnits(need.CheckIn, need.CheckOut)
	price := firstPositiveFloat(room.Price, room.TotalPrice, room.NightlyPrice)
	total, nightly, lead := room.TotalPrice, room.NightlyPrice, 0.0
	if total == 0 && nightly == 0 && price > 0 {
		switch room.PriceBasis {
		case models.PriceBasisRoomNightly:
			nightly = price
		case models.PriceBasisRoomTotal, models.PriceBasisTaxInclusiveTotal:
			total = price
		default:
			lead = price
		}
	}
	if (room.CheckIn != "" && need.CheckIn != "" && room.CheckIn != need.CheckIn) || (room.CheckOut != "" && need.CheckOut != "" && room.CheckOut != need.CheckOut) {
		return hotels.RoomType{}, false
	}
	if price <= 0 || strings.TrimSpace(room.Currency) == "" {
		// A room can be an unpriced container of dated rates. Keep these
		// without inventing a headline seller or copying its terms.
		for _, q := range room.InventoryOptions {
			if roomInventoryQuotePrice(q) > 0 && strings.TrimSpace(q.Currency) != "" {
				return hotels.RoomType{Name: firstNonEmpty(room.Name, q.ProviderRoomName, "Accommodation option"),
					Source: room.Source, SourceRefs: append([]models.SourceRef(nil), room.SourceRefs...),
					BedType: room.BedType, MaxGuests: room.MaxGuests, SizeM2: room.SizeM2, Description: room.Description,
					Amenities: append([]string(nil), room.Amenities...), InventoryOptions: models.MergeRoomInventoryQuotes(room.InventoryOptions)}, true
			}
		}
		return hotels.RoomType{}, false
	}
	provider, providerURL := searchRoomProviderAndURL(hotel, room)
	freeCancellation := truthyRoomBool(room.FreeCancellation)
	breakfastIncluded := truthyRoomBool(room.BreakfastIncluded)
	refundable := room.Refundable
	if refundable == nil && freeCancellation != nil && *freeCancellation {
		refundable = mcpBoolPtr(true)
	}
	board := room.Board
	if board == "" && breakfastIncluded != nil && *breakfastIncluded {
		board = "breakfast included"
	}
	matchConfidence := firstNonEmpty(room.MatchConfidence, models.RoomInventoryMatchExact)
	priceBasis := firstNonEmpty(room.PriceBasis, models.PriceBasisRoomTotal)
	if room.PriceBasis == "" && nightly > 0 && (total == 0 || room.PriceDerived == "total_price") {
		priceBasis = models.PriceBasisRoomNightly
	}
	priceConfidence := firstNonEmpty(room.PriceConfidence, models.PriceConfidenceRoomLevel)
	if lead > 0 {
		priceBasis, priceConfidence = models.PriceBasisLeadIn, models.PriceConfidenceUnverified
	}
	occupancyAdults, occupancyChildren := modelRoomOccupancy(room, need)
	units := need.Rooms
	if room.Rooms != nil {
		units = *room.Rooms
	}
	if room.Adults != nil {
		occupancyAdults = *room.Adults
	}
	if room.Adults != nil || room.ChildrenAges != nil {
		occupancyChildren = append([]int(nil), room.ChildrenAges...)
	}
	result := hotels.RoomType{
		Source:     room.Source,
		SourceRefs: append([]models.SourceRef(nil), room.SourceRefs...), Name: firstNonEmpty(room.Name, "Accommodation option"),
		Price:      price,
		PriceBasis: priceBasis, PriceConfidence: priceConfidence, PriceScope: room.PriceScope, PriceDerived: room.PriceDerived,
		NightlyPrice:       nightly,
		TotalPrice:         total,
		TaxesAndFees:       room.TaxesAndFees,
		TaxesFeesIncluded:  room.TaxesFeesIncluded,
		Currency:           strings.ToUpper(strings.TrimSpace(room.Currency)),
		Provider:           provider,
		ProviderURL:        providerURL,
		RateID:             room.RateID,
		RatePlanName:       room.RatePlanName,
		MatchConfidence:    matchConfidence,
		MaxGuests:          room.MaxGuests,
		BedType:            room.BedType,
		SizeM2:             room.SizeM2,
		Description:        room.Description,
		Amenities:          append([]string(nil), room.Amenities...),
		CancellationPolicy: room.CancellationPolicy,
		Refundable:         refundable,
		FreeCancellation:   freeCancellation,
		Board:              board,
		BreakfastIncluded:  breakfastIncluded,
		InventoryOptions: []models.RoomInventoryQuote{{Source: room.Source, LeadInPrice: lead,
			Provider:           provider,
			ProviderRoomName:   firstNonEmpty(room.Name, "Accommodation option"),
			ProviderRateName:   room.RatePlanName,
			ProviderURL:        providerURL,
			RateID:             room.RateID,
			MatchConfidence:    matchConfidence,
			NightlyPrice:       nightly,
			TotalPrice:         total,
			TaxesAndFees:       room.TaxesAndFees,
			TaxesFeesIncluded:  room.TaxesFeesIncluded,
			ChargeStatus:       room.ChargeStatus,
			Currency:           strings.ToUpper(strings.TrimSpace(room.Currency)),
			Refundable:         refundable,
			FreeCancellation:   freeCancellation,
			CancellationPolicy: room.CancellationPolicy,
			Board:              board,
			BreakfastIncluded:  breakfastIncluded,
			OccupancyAdults:    occupancyAdults,
			OccupancyChildren:  occupancyChildren,
			Rooms:              units,
			PriceBasis:         priceBasis,
			PriceScope:         room.PriceScope, PriceDerived: room.PriceDerived,
			PriceConfidence: priceConfidence,
			CheckedAt:       checkedAt,
			Freshness:       models.ClassifyFreshness(provider, checkedAt, checkedAt),
		}},
	}
	if len(room.InventoryOptions) > 0 {
		primary := result.InventoryOptions[0]
		result.InventoryOptions = room.Clone().InventoryOptions
		// Native enrichment normally supplies the base rate as an option.
		// Preserve it when only additional sellers were attached.
		found := false
		for _, q := range result.InventoryOptions {
			if quoteFromRoomSeller(q, result) && !differentQuotedParty(q, primary) {
				found = true
				break
			}
		}
		if !found {
			result.InventoryOptions = append(result.InventoryOptions, primary)
		}
	}
	return result, true
}

func propertyLevelRoomsFromHotelSources(hotel models.HotelResult, need models.AccommodationNeed, checkedAt time.Time) []hotels.RoomType {
	rooms := make([]hotels.RoomType, 0, len(hotel.Sources))
	for _, source := range hotel.Sources {
		// A monthly rent is not a stay total (#802): it stays on the
		// basis-labelled property row and never becomes a room total.
		if source.Price <= 0 || source.PriceBasis == models.PriceBasisMonthly ||
			source.MatchesRequest != nil && !*source.MatchesRequest ||
			source.CheckIn != "" && need.CheckIn != "" && source.CheckIn != need.CheckIn ||
			source.CheckOut != "" && need.CheckOut != "" && source.CheckOut != need.CheckOut {
			continue
		}
		currency := strings.ToUpper(strings.TrimSpace(source.Currency))
		if currency == "" {
			continue
		}
		provider := displayInventoryProvider(firstNonEmpty(source.Seller, source.Provider))
		providerURL := source.BookingURL
		nightly, total, derived := source.NightlyPrice, source.TotalPrice, source.PriceDerived
		var lead float64
		switch source.PriceBasis {
		case models.PriceBasisRoomNightly:
			nightly = firstPositiveFloat(nightly, source.Price)
		case models.PriceBasisRoomTotal, models.PriceBasisTaxInclusiveTotal:
			total = firstPositiveFloat(total, source.Price)
		default:
			lead = source.Price
		}
		checkIn, checkOut := need.CheckIn, need.CheckOut
		if source.CheckIn != "" || source.CheckOut != "" {
			checkIn, checkOut = source.CheckIn, source.CheckOut
		}
		nightly, total, derived = models.CompleteRoomPrices(nightly, total, source.PriceBasis, derived, checkIn, checkOut)
		adults, units := need.Adults, need.Rooms
		if source.Adults != nil {
			adults = *source.Adults
		}
		if source.Rooms != nil {
			units = *source.Rooms
		}
		var taxes float64
		if source.TaxesAndFees != nil {
			taxes = *source.TaxesAndFees
		}
		priceBasis := firstNonEmpty(source.PriceBasis, models.PriceBasisLeadIn)
		priceConfidence := firstNonEmpty(source.PriceConfidence, models.PriceConfidenceUnverified)
		sourceCheckedAt := source.RetrievedAt
		if sourceCheckedAt.IsZero() {
			sourceCheckedAt = checkedAt
		}
		rooms = append(rooms, hotels.RoomType{
			Name:   "Property lead-in rate",
			Price:  source.Price,
			Source: source.Provider, SourceRefs: append([]models.SourceRef(nil), source.SourceRefs...),
			RateID: source.RateID, NightlyPrice: nightly, TotalPrice: total,
			PriceDerived: derived, PriceScope: source.PriceScope, PriceBasis: priceBasis, PriceConfidence: priceConfidence,
			Currency:        currency,
			Provider:        provider,
			ProviderURL:     providerURL,
			RatePlanName:    "search result lead-in",
			MatchConfidence: models.RoomInventoryMatchPropertyLevelOnly,
			InventoryOptions: []models.RoomInventoryQuote{{
				Provider:         provider,
				ProviderRoomName: "Property lead-in rate",
				ProviderRateName: "search result lead-in",
				ProviderURL:      providerURL,
				MatchConfidence:  models.RoomInventoryMatchPropertyLevelOnly,
				Source:           source.Provider, RateID: source.RateID,
				NightlyPrice: nightly, TotalPrice: total, LeadInPrice: lead,
				PriceDerived: derived, PriceScope: source.PriceScope,
				TaxesAndFees: taxes, TaxesFeesIncluded: source.TaxesFeesIncluded, ChargeStatus: source.ChargeStatus,
				Refundable: source.Refundable, CancellationPolicy: source.CancellationPolicy, Board: source.Board,
				OccupancyChildren: append([]int(nil), source.ChildrenAges...),
				Warnings:          append([]string(nil), source.Warnings...),
				Currency:          currency,
				OccupancyAdults:   adults,
				Rooms:             units,
				PriceBasis:        priceBasis,
				PriceConfidence:   priceConfidence,
				CheckedAt:         sourceCheckedAt,
				Freshness:         models.ClassifyFreshness(provider, sourceCheckedAt, checkedAt),
			}},
		})
	}
	return rooms
}

func mergeDetailAndSearchInventoryRooms(detailRooms, searchRooms []hotels.RoomType) []hotels.RoomType {
	if len(searchRooms) == 0 {
		return detailRooms
	}
	out := make([]hotels.RoomType, 0, len(detailRooms)+len(searchRooms))
	seen := make(map[string]struct{}, len(detailRooms)+len(searchRooms))
	for _, room := range slices.Concat(detailRooms, searchRooms) {
		// Matching display names and amounts do not prove equal offers:
		// cancellation, board, occupancy, booking links and source IDs matter.
		// hotels.RoomType.Source is intentionally absent from its wire JSON.
		encoded, err := json.Marshal(struct {
			Channel string
			Room    hotels.RoomType
		}{room.Source, room})
		if err != nil {
			out = append(out, room)
			continue
		}
		key := string(encoded)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, room)
	}
	return out
}

func searchRoomProviderAndURL(hotel models.HotelResult, room models.Room) (string, string) {
	provider := strings.TrimSpace(room.Provider)
	link := strings.TrimSpace(room.ProviderURL)
	if provider != "" {
		return displayInventoryProvider(provider), link
	}
	// A coincidentally equal price is not a seller identifier.
	var match *models.PriceSource
	for i := range hotel.Sources {
		src := &hotel.Sources[i]
		if room.Source != "" && src.Provider != room.Source || link != "" && src.BookingURL != link {
			continue
		}
		if match != nil {
			return "Provider", link
		}
		match = src
	}
	if match == nil {
		return "Provider", link
	}
	return displayInventoryProvider(firstNonEmpty(match.Seller, match.Provider)), firstNonEmpty(link, match.BookingURL)
}

func modelRoomOccupancy(room models.Room, need models.AccommodationNeed) (int, []int) {
	adults := need.Adults
	children := append([]int(nil), need.ChildrenAges...)
	if room.MaxGuests <= 0 {
		return adults, children
	}
	total := adults + len(children)
	if total <= room.MaxGuests {
		return adults, children
	}
	if room.MaxGuests <= adults {
		return room.MaxGuests, nil
	}
	childSlots := room.MaxGuests - adults
	if childSlots < len(children) {
		children = children[:childSlots]
	}
	return adults, children
}

func truthyRoomBool(value bool) *bool {
	if !value {
		return nil
	}
	return mcpBoolPtr(true)
}

func mcpBoolPtr(value bool) *bool {
	return &value
}

func firstPositiveFloat(values ...float64) float64 {
	for _, value := range values {
		if value > 0 {
			return value
		}
	}
	return 0
}

func floatPricesEqual(a, b float64) bool {
	if a == 0 || b == 0 {
		return false
	}
	diff := a - b
	if diff < 0 {
		diff = -diff
	}
	return diff < 0.01
}

func displayInventoryProvider(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "google_hotels", "google hotels":
		return "Google Hotels"
	case "booking", "booking.com":
		return "Booking.com"
	case "hometogo", "home to go":
		return "HomeToGo"
	case "trivago":
		return "Trivago"
	case "airbnb":
		return "Airbnb"
	case "hostelworld":
		return "Hostelworld"
	case "":
		return "Provider"
	default:
		return strings.TrimSpace(provider)
	}
}

func hotelDetailsLimit(requested, available int) int {
	if available <= 0 {
		return 0
	}
	if requested <= 0 {
		requested = 3
	}
	if requested > 5 {
		requested = 5
	}
	if requested > available {
		return available
	}
	return requested
}

func hotelDetailsSummary(result hotelDetailsSearchResponse, location string) string {
	return hotelDetailsSummaryText(result, location) + hotelUnpricedNote(result.UnpricedOmitted) + hotelFartherNote(result.FartherOmitted, result.MaxDistanceKm, result.ProviderStatuses) +
		hotelMonthlyNote(result.MonthlyOmitted, detailRows(result.Hotels))
}

func detailRows(in []hotelWithDetails) []models.HotelResult {
	out := make([]models.HotelResult, len(in))
	for i := range in {
		out[i] = in[i].HotelResult
	}
	return out
}

func hotelDetailsSummaryText(result hotelDetailsSearchResponse, location string) string {
	if !result.Success || result.TotalAvailable == 0 {
		if result.Error != "" {
			return fmt.Sprintf("Detailed hotel search in %s failed: %s", location, result.Error)
		}
		if msg, ok := incompleteAbsence("hotels in "+location, result.ProviderStatuses); ok {
			return msg
		}
		return fmt.Sprintf("No hotels found in %s.", location)
	}

	summary := fmt.Sprintf("Enriched %d of %d hotels in %s.", result.Count, result.TotalAvailable, location)
	for _, hotel := range result.Hotels {
		if hotel.PriceBasis == models.PriceBasisMonthly {
			summary = fmt.Sprintf("Showing %d of %d properties in %s. Monthly rentals are discovery results only.", result.Count, result.TotalAvailable, location)
			break
		}
	}
	roomCount := 0
	errorCount := 0
	freeCancelCount := 0
	breakfastCount := 0
	verifiedRateCount := 0
	leadCount := 0
	for _, hotel := range result.Hotels {
		errorCount += len(hotel.DetailErrors)
		if hotel.VerifiedRate != nil &&
			hotel.VerifiedRate.PriceBasis != models.PriceBasisLeadIn &&
			hotel.VerifiedRate.PriceConfidence != models.PriceConfidenceUnverified {
			verifiedRateCount++
		}
		for _, room := range hotel.RoomTypes {
			if room.MatchConfidence == models.RoomInventoryMatchPropertyLevelOnly || room.PriceBasis == models.PriceBasisLeadIn {
				leadCount++
				continue
			}
			roomCount++
			if roomHasFreeCancellation(room) {
				freeCancelCount++
			}
			if room.BreakfastIncluded != nil && *room.BreakfastIncluded {
				breakfastCount++
			}
		}
	}
	if roomCount > 0 {
		summary += fmt.Sprintf(" Found %d room type%s.", roomCount, pluralSuffix(roomCount))
	}
	if leadCount > 0 {
		summary += fmt.Sprintf(" %d property-level price%s without a confirmed room.", leadCount, pluralSuffix(leadCount))
	}
	if verifiedRateCount > 0 {
		verb := "have"
		if verifiedRateCount == 1 {
			verb = "has"
		}
		summary += fmt.Sprintf(" %d hotel%s %s room-level verified_rate.", verifiedRateCount, pluralSuffix(verifiedRateCount), verb)
	}
	if freeCancelCount > 0 {
		summary += fmt.Sprintf(" %d with free cancellation.", freeCancelCount)
	}
	if breakfastCount > 0 {
		summary += fmt.Sprintf(" %d with breakfast included.", breakfastCount)
	}
	if errorCount > 0 {
		summary += fmt.Sprintf(" %d detail lookup%s had partial failures.", errorCount, pluralSuffix(errorCount))
	}
	if note := result.Completeness.IncompleteNote(); note != "" {
		summary = note + " " + summary
	}
	return summary
}

// roomHasFreeCancellation reports whether a room's parsed metadata indicates
// free cancellation. It only returns true when the provider surfaced an
// affirmative signal (explicit flag or normalized policy); absent data
// (nil pointer, empty policy) returns false rather than fabricating a claim.
func roomHasFreeCancellation(room hotels.RoomType) bool {
	if room.FreeCancellation != nil && *room.FreeCancellation {
		return true
	}
	return room.CancellationPolicy == "free_cancellation"
}
