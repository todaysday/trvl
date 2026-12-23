package mcp

import "github.com/MikkoParkkola/trvl/internal/hotels"

// schema_hotels.go holds the JSON Schema + input-property builders for the hotel/accommodation MCP tools, extracted from tools_hotels.go to keep that file focused on tool registration + orchestration (file hygiene: <=800 LOC).

// hotelSearchOutputSchema returns the JSON Schema for HotelSearchResult.
func hotelSearchOutputSchema() interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"success": schemaBool(),
			"count":   schemaIntDesc("Hotels in this response; budget_omitted counts the rows the page limit left out."),
			"hotels": schemaArray(map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"name":                  schemaString(),
					"hotel_id":              schemaString(),
					"rating":                schemaNum(),
					"review_count":          schemaInt(),
					"stars":                 schemaInt(),
					"price":                 hotelPriceSchema(),
					"nightly_price":         schemaNumDesc("Nightly amount for the requested party when the quote unit is known."),
					"total_price":           schemaNumDesc("Amount for the dated stay. A calculated total does not confirm taxes, fees or availability."),
					"price_scope":           schemaStringDesc("Which party the amount covers when known. Per-room prices are scaled once for the headline."),
					"price_derived":         schemaStringDesc("Calculated field, either nightly_price or total_price. Other fields retain provider amounts."),
					"currency":              schemaString(),
					"address":               schemaString(),
					"lat":                   schemaNum(),
					"lon":                   schemaNum(),
					"hostelworld_inventory": schemaStringDesc("Hostelworld offer type: beds or rooms. The headline covers the party. Verify taxes and availability."),
					"property_type":         schemaStringDesc("Inferred lodging type: hotel, hostel, apartment, vacation_rental, resort, bnb, villa, or unknown."),
					"booking_url":           schemaString(),
					"amenities":             schemaStringArray(),
					"unverified_amenities":  schemaStringArrayDesc("Requested amenities not confirmed by the available listing data."),
					"eco_certified":         schemaBool(),
					"price_basis":           schemaStringDesc("Basis for primary price: lead_in, room_nightly, room_total, or tax_inclusive_total, or monthly (rent for a month, considered from 22 requested nights)."),
					"monthly_option":        monthlyOptionSchema(),
					"nightly_equivalent":    schemaNumDesc("Monthly rentals: approximate figure, monthly rent x 12 / 365, given only where the provider charges part-months by the day. Not a nightly rate."),
					"monthly_billing":       schemaStringDesc("Monthly rentals: how a part-month is charged: prorated_daily, per_listing (the listing picks daily, fortnightly or whole-month), or not_stated."),
					"min_stay_nights":       schemaIntDesc("Monthly rentals: the listing's minimum stay in nights, when it publishes one."),
					"min_stay_months":       schemaIntDesc("Monthly rentals: the listing's minimum stay in months, when it publishes one."),
					"price_confidence":      schemaStringDesc("Confidence for primary price: unverified, room_level, or verified."),
					"headline_provider":     schemaStringDesc("Provider whose quote is the headline price (the most trusted one; cheapest_source can name a cheaper lead-in)."),
					"price_provenance":      schemaStringDesc("unavailable when no source carries a usable price; absent otherwise."),
					"retrieved_at":          schemaStringDesc("Time trvl retrieved the primary price."),
					"freshness":             schemaStringDesc("Freshness class for primary price: live, recent, or stale."),
					"price_warnings":        schemaStringArray(),
					"savings":               schemaNumDesc("Price spread between comparable sources in headline currency, per night for dated nightly and stay-total quotes"),
					"cheapest_source":       schemaStringDesc("Provider with lowest price"),
					"sources": schemaArray(map[string]interface{}{
						"type": "object",
						"properties": map[string]interface{}{
							"provider":         schemaString(),
							"seller":           schemaStringDesc("Party offering this quote when it is not the provider that fetched it, e.g. Hotels.com in Google's partner list."),
							"price":            hotelPriceSchema(),
							"warnings":         schemaStringArray(),
							"price_provenance": schemaStringDesc("unavailable for listings without a quote."),
							"nightly_price":    schemaNumDesc("Nightly amount in the original quote currency and scope."),
							"total_price":      schemaNumDesc("Stay amount in the original quote currency and scope."),
							"price_scope":      schemaStringDesc("Original quote scope when known, entire_party, per_room or per_person."),
							"price_derived":    schemaStringDesc("Calculated field, either nightly_price or total_price."),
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
			"max_distance_km":   schemaNumDesc("Distance cap applied around the city centre (25 by default; absent when none applied)."),
			"monthly_omitted":   schemaIntDesc("Monthly rentals left out: their prices are monthly rents, not nightly rates. Searches from 22 nights also consider a full calendar month when the listing minimum allows it."),
			"unpriced_omitted":  schemaIntDesc("Hotels excluded because a requested nightly price limit requires a usable rate."),
			"farther_omitted":   schemaIntDesc("Hotels trvl left out for being farther than max_distance_km. Below 25 km Google is also asked for that radius and withholds farther hotels itself, so the count then covers only what trvl removed."),
			"budget_omitted":    budgetOmittedSchema(),
			"provider_statuses": schemaArrayDesc("Per-provider outcome (Google Hotels / Trivago / Booking / Airbnb / Hostelworld / configured providers). Status may be checked_hit, checked_no_hit, timeout, failed, skipped, disabled, or circuit_broken.", searchProviderStatusSchema()),
			"error":             schemaString(),
		},
		"required": []string{"success", "count"},
	}
}

// hotelPricesOutputSchema returns the JSON Schema for HotelPriceResult.
func hotelPricesOutputSchema() interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"success":   schemaBool(),
			"hotel_id":  schemaString(),
			"name":      schemaString(),
			"check_in":  schemaString(),
			"check_out": schemaString(),
			"providers": schemaArray(map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"provider":              schemaString(),
					"price":                 schemaNum(),
					"currency":              schemaString(),
					"nightly_price":         schemaNumDesc("Nightly rate when the provider exposes it separately."),
					"total_price":           schemaNumDesc("Total stay price when the provider exposes it separately."),
					"provider_url":          schemaString(),
					"price_basis":           schemaStringDesc("lead_in, room_nightly, room_total, or tax_inclusive_total."),
					"price_confidence":      schemaStringDesc("unverified, room_level, or verified."),
					"official":              schemaBoolDesc("Present and true only when the upstream source explicitly marks this seller as the property's official site. Absence means not established, never 'not official'. Does not affect price ordering."),
					"link_durability":       schemaStringDesc("stable for a direct OTA link; expiring for a google.com aclk ad-click redirect lasting a day to two. Empty when absent. Dead vacation-rental redirects are stripped."),
					"tax_added_at_checkout": schemaBoolDesc("True when the shown total equals the pre-tax figure, so taxes and fees are added at checkout and the price will grow."),
					"free_cancellation":     schemaBoolDesc("Present and true only when the seller explicitly offers free cancellation; absence means unknown, not non-refundable."),
					"free_cancellation_until": schemaStringDesc(
						"Seller-stated free-cancellation deadline as received, when present.",
					),
				},
				"required": []string{"provider", "price", "currency"},
			}),
			"booking_fallback_url": schemaStringDesc("Durable Booking.com property+date deep-link that never 404s, used when a provider link expires."),
			"tourist_tax_note":     schemaStringDesc("Descriptive caveat that a local tourist or city tax may be payable in cash at the property and is not in any online total. Never a numeric estimate; never affects ranking."),
			"price_position": map[string]interface{}{
				"type":        "object",
				"description": "Where this stay's cheapest price sits in its own history (MIK-6229). Only assert a verdict when confident=true.",
				"properties": map[string]interface{}{
					"band":          schemaStringDesc("one of: low, typical, high (plus a not-confident marker when history is too sparse)"),
					"verdict":       schemaStringDesc("one of: buy, wait, neutral (plus a not-confident marker when history is too sparse)"),
					"current":       schemaNum(),
					"low":           schemaNum(),
					"high":          schemaNum(),
					"median":        schemaNum(),
					"vs_median_pct": schemaNum(),
					"observations":  schemaInt(),
					"confident":     schemaBool(),
				},
			},
			"booking_readiness":                 schemaStringDesc("Composite booking-readiness verdict (MIK-6232) for the selected lowest-price seller, one of: ready, caution, unverified. 'ready' requires that same seller to have a verified price AND stable link AND confirmed identity AND known refundability; signals are never borrowed from another seller. Treat anything below ready as 'verify before booking' and tell the user why via booking_readiness_reasons."),
			"booking_readiness_reasons":         schemaStringArrayDesc("Which signals drove the readiness verdict down (e.g. 'refundability not known')."),
			"booking_readiness_ceiling":         schemaStringDesc("Present only when the selected lowest-price seller cannot reach 'ready' because it did not supply cancellation terms. Seller refundability is carried when the provider exposes it, so this ceiling is conditional rather than permanent. IMPORTANT: it explains missing evidence only; booking_readiness_reasons may still report actionable findings such as an expiring link or an unverified price. Use hotel_rooms for richer room-level evidence."),
			"booking_readiness_ceiling_reasons": schemaStringArrayDesc("Which signals this endpoint cannot supply at all, as distinct from ones it looked for and did not find."),
			"notice":                            schemaString(),
			"error":                             schemaString(),
		},
		"required": []string{"success"},
	}
}

func hotelSearchInputProperties() map[string]Property {
	return map[string]Property{
		"location":                      {Type: "string", Description: "Location name or address (e.g., Helsinki, Tokyo, Manhattan New York)"},
		"hotel_name":                    {Type: "string", Description: "PriceWin only. Filter by property name. Keep the city in location."},
		"area":                          {Type: "string", Description: "PriceWin only. Filter within the city by neighborhood, beach or landmark. For example, set location to London and area to Shoreditch."},
		"check_in":                      {Type: "string", Description: "Check-in date in YYYY-MM-DD format"},
		"check_out":                     {Type: "string", Description: "Requested check-out in YYYY-MM-DD format. From 22 nights, results may also include a full-month rental with a later rental_check_out."},
		"guests":                        {Type: "integer", Description: "Number of guests (default: 2)"},
		"hostelworld_inventory":         {Type: "string", Enum: []string{"beds", "rooms", "both"}, Default: "both", Description: "Hostelworld only: include dorm beds, private rooms, or both. Does not affect other providers."},
		"children_ages":                 {Type: "array", Description: "Child ages for occupancy-aware room searches, e.g. [7,10]", Items: &Property{Type: "integer"}},
		"rooms":                         {Type: "integer", Description: "Number of rooms or units requested (default: provider default)"},
		"currency":                      {Type: "string", Description: "Currency code (e.g. USD, EUR). Defaults to USD"},
		"stars":                         {Type: "integer", Description: "Minimum star rating 1-5 (default: no filter)"},
		"sort":                          {Type: "string", Default: hotels.DefaultDatedSort, Description: "Defaults to total_price, lowest first for the requested stay. Totals may exclude charges. Other orders include price, nightly_price, expensive, rating, distance, stars and recommended. Supported sources also accept newest (alias recent), popularity, review_count and nights_covered. Read ordering_by_source for pagination coverage and price basis."},
		"sort_order":                    {Type: "string", Description: "Direction asc or desc. Requires an explicit price, expensive, nightly_price, total_price, rating, review_count, nights_covered, newest or popularity sort. Native ordering varies by provider. Fallbacks only rank fetched results when a comparable field exists; they do not select better unseen rows."},
		"min_price":                     {Type: "number", Description: "Minimum nightly price for the entire requested party and all rooms. Inclusive, zero allowed. Unconfirmed prices appear separately."},
		"max_price":                     {Type: "number", Description: "Maximum nightly price for the entire requested party and all rooms. Inclusive, positive and at least min_price."},
		"max_total_price":               {Type: "number", Description: "OpenBNB maximum quoted USD total for the actual dates of each stay, including partial stays. Zero is a literal cap. Omit for no cap."},
		"max_pages":                     {Type: "integer", Description: "Optional provider page cap. Google Hotels defaults to one batch. HotelsCombined defaults to 3, Agoda to 1, PriceWin to 20. OpenBNB and Trivago can run sequential price bands when uncapped."},
		"target_results":                {Type: "integer", Description: "OpenBNB pagination target of 1–100 unique filtered results. Whole pages may exceed the target. Partial searches run separately."},
		"cursor":                        {Type: "string", Description: `Continuation cursor. Requires sources=["openbnb"]. Fetches one page unless target_results is set. Incompatible with discover_partial_stays.`},
		"place_id":                      {Type: "string", Description: "Google Maps Place ID for OpenBNB. Supply location too. Other providers still use the location name."},
		"ne_lat":                        {Type: "number", Description: "OpenBNB north latitude from -90 to 90. Set all four map coordinates to skip geocoding."},
		"ne_lng":                        {Type: "number", Description: "OpenBNB east longitude from -180 to 180. Can be less than sw_lng across the antimeridian."},
		"sw_lat":                        {Type: "number", Description: "OpenBNB south latitude from -90 to ne_lat."},
		"sw_lng":                        {Type: "number", Description: "OpenBNB west longitude from -180 to 180."},
		"date_flexibility_days":         {Type: "integer", Description: "OpenBNB flexibility around arrival and departure in days. Choose 0 (exact), 1, 2, 3, 7 or 14. Check each quote's dates."},
		"discover_partial_stays":        {Type: "boolean", Description: "OpenBNB also seeks shorter stays within the requested dates. Quotes cover only the matched nights. Default false."},
		"min_partial_nights":            {Type: "integer", Description: "Minimum nights in shorter OpenBNB searches (at least 1, default 2). Requires discover_partial_stays."},
		"max_partial_searches":          {Type: "integer", Description: "Maximum extra OpenBNB date searches (1–8, default 6). Requires discover_partial_stays."},
		"infants":                       {Type: "integer", Description: "Infant count, separate from guests and children_ages. Applied by OpenBNB and supported rental providers; check source occupancy coverage."},
		"pets":                          {Type: "integer", Description: "Pet count, separate from guests. Applied by OpenBNB and supported rental providers; pet acceptance and additional charges require source confirmation."},
		"min_rating":                    {Type: "number", Description: "Minimum guest rating on 0-10 scale, e.g. 8.0 (default: no filter)"},
		"max_distance":                  {Type: "number", Description: "Maximum distance from city center in km. Default 25, or 0 (no limit) for OpenBNB-only searches with map bounds or place_id. Farther hotels count toward farther_omitted."},
		"hotelscombined_sites":          {Type: "array", Items: &Property{Type: "string"}, Description: "HotelsCombined only: select booking-site codes, e.g. Agoda.com or Booking.com; availability varies by search"},
		"hotelscombined_excluded_sites": {Type: "array", Items: &Property{Type: "string"}, Description: "HotelsCombined only: exclude booking-site codes, e.g. Agoda.com; cannot combine with hotelscombined_sites"},
		"hotelscombined_types":          {Type: "array", Items: &Property{Type: "string"}, Description: "HotelsCombined property types: hotel, hostel, resort, bed and breakfast, guesthouse, apartment hotel, inn, motel, apartment, chalet, condo, homestay, house, lodge, studio, villa, campground, capsule hotel, holiday park, houseboat, love hotel"},
		"hotelscombined_styles":         {Type: "array", Items: &Property{Type: "string"}, Description: "HotelsCombined only: budget, family, golf, luxury, romantic, spa, trendy"},
		"hotelscombined_deals":          {Type: "array", Items: &Property{Type: "string"}, Description: "HotelsCombined only: member rates, private deals"},
		"amenities":                     {Type: "string", Description: "Request amenities (comma-separated, e.g. pool,wifi,breakfast); supported provider filters are applied, and unconfirmed amenities are listed in unverified_amenities"},
		"enrich_amenities":              {Type: "boolean", Description: "Fetch detail pages for top results to get full amenity lists (slower, default: false)"},
		"force_refresh":                 {Type: "boolean", Description: "Bypass the Google Hotels discovery cache for this search."},
		"max_price_age":                 {Type: "integer", Description: "Maximum Google Hotels discovery age in seconds (0 forces a live request, capped at 600 seconds)."},
		"enrich_rooms":                  {Type: "boolean", Description: "Opt into room-level lookups on up to five discovery results. Off by default. search_accommodations still verifies its shortlist."},
		"free_cancellation":             {Type: "boolean", Description: "Only show hotels with free cancellation (default: false)"},
		"refundable_required":           {Type: "boolean", Description: "Only treat refundable or free-cancellation room rates as matching the requested need (default: false)"},
		"property_type":                 {Type: "string", Description: "Filter by property type: hotel, apartment, hostel, resort, bnb, or villa (default: no filter)"},
		"brands":                        {Type: "array", Items: &Property{Type: "string"}, Description: "Google Hotels, one room. Brand families include " + gHotelsBrandFamilies + "."},
		"special_offers":                {Type: "boolean", Description: "Google Hotels, one room. Request active deals."},
		"brand":                         {Type: "string", Description: "Filter by hotel brand/chain name (case-insensitive substring match, e.g. hilton, marriott, ibis)"},
		"eco_certified":                 {Type: "boolean", Description: "Only show eco-certified hotels with sustainability certifications (default: false)"},
		"min_bedrooms":                  {Type: "integer", Description: "Minimum bedrooms for supported accommodation providers. Native filters and checks of published layout data vary by source; see list_filters. Omit for no minimum."},
		"min_bathrooms":                 {Type: "integer", Description: "Minimum bathrooms for supported accommodation providers. Native filters and checks of published layout data vary by source; see list_filters. Omit for no minimum."},
		"min_beds":                      {Type: "integer", Description: "Minimum beds for supported accommodation providers. Source coverage varies; unknown layout data does not verify a match. Omit for no minimum."},
		"room_type":                     {Type: "string", Description: "Accommodation type: entire_home, private_room, shared_room or hotel_room. Applied by OpenBNB and supported rental providers; see list_filters for source coverage. Omit for no type filter."},
		"superhost":                     {Type: "boolean", Description: "Only show Superhost listings (Airbnb, default: false)"},
		"instant_book":                  {Type: "boolean", Description: "Only show instant-bookable listings (Airbnb, default: false)"},
		"guest_favorite":                {Type: "boolean", Description: "Request Airbnb Guest Favorites through OpenBNB."},
		"luxe":                          {Type: "boolean", Description: "Request Airbnb Luxe listings through OpenBNB."},
		"private_bathroom":              {Type: "boolean", Description: "Request a private ensuite bathroom through OpenBNB. Verify in the listing details."},
		"min_review_count":              {Type: "integer", Description: "Minimum reviews. Applied before OpenBNB pagination targets and locally elsewhere. Positive values exclude unknown counts."},
		"host_languages":                {Type: "array", Items: &Property{Type: "string"}, Description: "OpenBNB host language codes. Supported codes include " + openBNBHostLanguages + "."},
		"max_distance_m":                {Type: "integer", Description: "Maximum distance from city center in meters (Booking, default: no filter)"},
		"sustainable":                   {Type: "boolean", Description: "Only show eco/sustainable properties (Booking, default: false)"},
		"meal_plan":                     {Type: "boolean", Description: "Only show properties with breakfast/meals included (Booking, default: false)"},
		"include_sold_out":              {Type: "boolean", Description: "Include sold-out properties in results (Booking, default: false)"},
		"must_have_kitchen":             {Type: "boolean", Description: "Require a kitchen in the returned accommodation offer (default: false)"},
		"must_have_wifi":                {Type: "boolean", Description: "Require Wi-Fi in the returned accommodation offer (default: false)"},
		"must_have_workspace":           {Type: "boolean", Description: "Require a dedicated workspace or desk in the returned accommodation offer (default: false)"},
	}
}

func hotelReviewsOutputSchema() interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"success":  schemaBool(),
			"hotel_id": schemaString(),
			"name":     schemaString(),
			"summary": map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"average_rating":   schemaNum(),
					"total_reviews":    schemaInt(),
					"rating_breakdown": schemaObject(),
				},
			},
			"reviews": schemaArray(map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"rating": schemaNum(),
					"text":   schemaString(),
					"author": schemaString(),
					"date":   schemaString(),
				},
			}),
			"count":          schemaIntDesc("Reviews in this response."),
			"budget_omitted": budgetOmittedSchema(),
			"error":          schemaString(),
		},
		"required": []string{"success"},
	}
}

func hotelRoomsOutputSchema() interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"success":                   schemaBool(),
			"hotel_id":                  schemaString(),
			"name":                      schemaString(),
			"check_in":                  schemaString(),
			"check_out":                 schemaString(),
			"rooms":                     schemaArray(hotelRoomTypeSchema()),
			"booking_readiness":         schemaStringDesc("Composite booking-readiness verdict (MIK-6232), one of: ready, caution, unverified. Reachable to 'ready' when one concrete room offer carries every required signal; signals are never combined across rooms. Anything below ready means verify before booking."),
			"booking_readiness_reasons": schemaStringArrayDesc("Which signals drove the readiness verdict down."),
			"budget_omitted":            budgetOmittedSchema(),
			"error":                     schemaString(),
		},
		"required": []string{"success"},
	}
}

func hotelPriceSchema() map[string]any {
	return map[string]any{
		"type":        []string{"number", "null"},
		"description": "Quoted amount, or null when no price is available. A missing quote never means a free stay.",
	}
}
