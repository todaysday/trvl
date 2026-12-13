package mcp

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
)

type accommodationSearchResponse struct {
	SplitStays                 []splitStay      `json:"split_stays,omitempty"`
	SplitStaySearch            *splitStaySearch `json:"split_stay_search,omitempty"`
	searchMetadata             *models.HotelSearchMetadata
	Success                    bool                           `json:"success"`
	Need                       models.AccommodationNeed       `json:"need"`
	Count                      int                            `json:"count"`
	MatchingCount              int                            `json:"matching_count"`
	BookingReadyCount          int                            `json:"booking_ready_count"`
	FinalTripCostReadyCount    int                            `json:"final_trip_cost_ready_count"`
	CandidateCount             int                            `json:"candidate_count"`
	MonthlyVerification        *monthlyVerification           `json:"monthly_verification,omitempty"`
	MonthlyAlternatives        []monthlyAlternative           `json:"monthly_alternatives,omitempty"`
	MonthlyAlternativesOmitted int                            `json:"monthly_alternatives_omitted,omitempty"`
	TotalAvailable             int                            `json:"total_available,omitempty"`
	Offers                     []models.AccommodationOffer    `json:"offers"`
	RejectedOffers             []models.AccommodationOffer    `json:"rejected_offers,omitempty"`
	Candidates                 []accommodationCandidate       `json:"candidates,omitempty"`
	Evidence                   []models.AccommodationEvidence `json:"evidence,omitempty"`
	ProviderStatuses           []models.ProviderStatus        `json:"provider_statuses,omitempty"`
	Completeness               models.Completeness            `json:"completeness,omitempty"`
	Suggestions                []Suggestion                   `json:"suggestions,omitempty"`
	Warnings                   []string                       `json:"warnings,omitempty"`
	Destination                *models.DestinationInfo        `json:"destination,omitempty"`
	MaxDistanceKm              float64                        `json:"max_distance_km,omitempty"`
	UnpricedOmitted            int                            `json:"unpriced_omitted,omitempty"`
	FartherOmitted             int                            `json:"farther_omitted,omitempty"`
	// BudgetOmitted counts offers the 50 KB reply budget left out.
	BudgetOmitted int    `json:"budget_omitted,omitempty"`
	Error         string `json:"error,omitempty"`
}

type accommodationCandidate struct {
	Sources                models.HotelSources    `json:"sources,omitempty"`
	SourcesOmitted         int                    `json:"sources_omitted,omitempty"`
	SourceRefs             []models.SourceRef     `json:"source_refs,omitempty"`
	HeadlineProvider       string                 `json:"headline_provider,omitempty"`
	UnverifiedAmenities    []string               `json:"unverified_amenities,omitempty"`
	RelaxedAmenities       []string               `json:"relaxed_amenities,omitempty"`
	AmenityMatchStatus     string                 `json:"amenity_match_status,omitempty"`
	Name                   string                 `json:"name"`
	HotelID                string                 `json:"hotel_id,omitempty"`
	Rating                 float64                `json:"rating,omitempty"`
	ReviewCount            int                    `json:"review_count,omitempty"`
	Stars                  int                    `json:"stars,omitempty"`
	NightlyPrice           float64                `json:"nightly_price,omitempty"`
	TotalPrice             float64                `json:"total_price,omitempty"`
	PriceScope             string                 `json:"price_scope,omitempty"`
	PriceDerived           string                 `json:"price_derived,omitempty"`
	LeadInPrice            float64                `json:"lead_in_price,omitempty"`
	Currency               string                 `json:"currency,omitempty"`
	Address                string                 `json:"address,omitempty"`
	PropertyType           string                 `json:"property_type,omitempty"`
	BookingURL             string                 `json:"booking_url,omitempty"`
	PriceBasis             string                 `json:"price_basis,omitempty"`
	PriceConfidence        string                 `json:"price_confidence,omitempty"`
	PriceProvenance        models.PriceProvenance `json:"price_provenance,omitempty"`
	Freshness              string                 `json:"freshness,omitempty"`
	PriceWarnings          []string               `json:"price_warnings,omitempty"`
	OfferCount             int                    `json:"offer_count"`
	MatchingOfferCount     int                    `json:"matching_offer_count"`
	BookingReadyOfferCount int                    `json:"booking_ready_offer_count"`
	DetailErrors           []hotelDetailError     `json:"detail_errors,omitempty"`
}

var (
	// accommodationRoomLookupTimeout bounds one candidate's room-level fetch
	// during stage-2 selection. The Booking.com path is the only source of
	// exact_room_match prices, and behind Booking's WAF it needs >=2 HTTP
	// round-trips (initial 202 challenge + cookie re-harvest retry). The old
	// 20s budget equalled a single batchexec request timeout, so it could
	// never complete the WAF dance — every WAF-gated hotel degraded to
	// property_level_only and booking_ready_count stayed 0 (issue #277
	// defect 2). Match the reverify budget so the first pass can also reach a
	// room-level price. Per-candidate lookups run concurrently (worker pool),
	// so this lifts wall-clock by ~one timeout, not N, and the outer tool
	// deadline (toolTimeout / caller ctx) still clips it when the budget is
	// already spent on search.
	accommodationRoomLookupTimeout         = 45 * time.Second
	accommodationReverifyRoomLookupTimeout = 45 * time.Second
)

// accommodationVerifyResult holds one candidate hotel's room-level verification
// output, collected by a worker so the shortlist can be verified concurrently
// while the final merge preserves deterministic candidate order.
type accommodationVerifyResult struct {
	rooms     []hotels.RoomType
	candidate accommodationCandidate
	offers    []models.AccommodationOffer
	rejected  []models.AccommodationOffer
	evidence  []models.AccommodationEvidence
}

// accommodationVerifyConcurrency bounds the parallel candidate-verification
// worker pool. Room lookups are network-bound, so a small fixed cap keeps peak
// goroutines/sockets predictable without re-introducing serial latency.
func accommodationVerifyConcurrency(n int) int {
	const maxWorkers = 6
	if n < maxWorkers {
		return n
	}
	return maxWorkers
}

func searchAccommodationsTool() ToolDef {
	props := hotelSearchInputProperties()
	addSplitInputs(props)
	props["adults"] = Property{Type: "integer", Description: "Number of adult travellers. If guests is omitted, guests becomes adults + len(children_ages)."}
	props["accommodation_type"] = Property{Type: "string", Description: "Requested accommodation product: hotel_room, entire_apartment, private_room, shared_room, hostel_bed, or villa."}
	props["preferred_amenities"] = Property{Type: "string", Description: "Nice-to-have amenities, comma-separated. They are echoed for ranking/explanation but do not hard-block offers."}
	props["neighborhoods"] = Property{Type: "string", Description: "Preferred neighborhoods or areas, comma-separated."}
	props["max_total_price"] = Property{Type: "number", Description: "Maximum total price for the party. Monthly alternatives must fit known dated costs or a full advertised rent. Provisional results can have extra costs. One monthly rent cannot establish a longer stay total. OpenBNB also filters each quoted stay in USD before pagination, including partial stays. Omit for no cap. Use max_price for nightly discovery filtering."}
	props["free_cancellation_required"] = Property{Type: "boolean", Description: "Only treat room/apartment rates with explicit free cancellation as matching the requested need. This also asks providers to filter for free-cancellation options when they support it."}
	props["must_have_washing_machine"] = Property{Type: "boolean", Description: "Require washer/washing-machine evidence in the returned room or apartment offer."}
	props["monthly_verification_limit"] = Property{Type: "integer", Description: "Check dated costs directly for this many monthly listings independently of hotel room checks (default 3, max 5, 0 disables). Price sorting groups confirmed totals, estimates and incomplete costs."}
	props["max_candidates"] = Property{Type: "integer", Description: "Maximum exact-date properties to check for rooms (hard cap 8). When omitted, check 5 and try up to 3 more only if none match. Monthly alternatives use a separate cap (default 5)."}
	props["max_offers"] = Property{Type: "integer", Description: "Maximum criteria-matched offers to return (default: 12, max: 40)."}
	props["include_unmatched"] = Property{Type: "boolean", Description: "Include room-level offers that were rejected with missing/unknown criteria in rejected_offers (default: true)."}
	props["include_candidates"] = Property{Type: "boolean", Description: "Include discovery candidates and per-candidate detail errors (default: true)."}
	props["reverify_only"] = Property{Type: "boolean", Description: "Skip property discovery and refresh room-level availability for a known hotel_id before presenting booking options."}
	props["hotel_id"] = Property{Type: "string", Description: "Known Google Hotels entity ID to refresh when reverify_only is true."}
	props["property_name"] = Property{Type: "string", Description: "Known property name to display when reverify_only is true."}
	props["room_name"] = Property{Type: "string", Description: "Optional room name to reverify and filter before handoff."}
	props["offer_id"] = Property{Type: "string", Description: "Optional trvl offer_id to reverify and filter before handoff."}
	props["booking_url"] = Property{Type: "string", Description: "Optional booking/deep-link URL used for richer room-level verification."}
	props["expected_total_price"] = Property{Type: "number", Description: "Previously shown total stay price. Reverification reports price deltas against it when currency matches."}
	props["expected_currency"] = Property{Type: "string", Description: "Currency for expected_total_price when it differs from currency."}

	return ToolDef{
		Name:        "search_accommodations",
		Title:       "Search Accommodations",
		Description: "Criteria-first accommodation search for traveller decisions. Use this before recommending where to stay: it captures the requested room/apartment need, searches candidate properties, verifies room-level rates for the shortlist, and returns only criteria-matched room/apartment offers in offers. Raw hotel lead-in prices stay in candidates and must not be used as final booking advice. Rejected room-level offers include missing_criteria and unknown_criteria so the user can see why they were not ranked. Set reverify_only=true with hotel_id before booking handoff to refresh the exact room quote and evidence ledger.",
		InputSchema: InputSchema{
			Type:       "object",
			Properties: props,
			Required:   []string{"location", "check_in", "check_out"},
		},
		OutputSchema: accommodationSearchOutputSchema(),
		Annotations: &ToolAnnotations{
			Title:          "Search Accommodations",
			ReadOnlyHint:   true,
			IdempotentHint: true,
			OpenWorldHint:  true,
		},
	}
}

func accommodationSearchOutputSchema() interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"success":                     schemaBool(),
			"need":                        schemaObject(),
			"split_stays":                 schemaArrayDesc("Up to 3 two-property combinations covering the requested stay exactly. A known_total can exclude unconfirmed costs. Each segment has separate dates and references.", splitStaySchema()),
			"split_stay_search":           schemaObject(),
			"count":                       schemaInt(),
			"matching_count":              schemaInt(),
			"booking_ready_count":         schemaInt(),
			"final_trip_cost_ready_count": schemaInt(),
			"candidate_count":             schemaInt(),
			"monthly_verification": map[string]any{"type": "object", "properties": map[string]any{
				"checked": schemaInt(), "errors": schemaInt(), "unavailable": schemaInt(), "over_budget": schemaInt(), "budget_unknown": schemaInt(),
			}},
			"monthly_alternatives":         schemaArrayDesc("Monthly listings from 22 nights, excluded from exact-date offers and readiness counts. Priced leases requiring later checkout include monthly_option.", monthlyAlternativeSchema()),
			"monthly_alternatives_omitted": schemaIntDesc("Additional monthly alternatives omitted by display or reply limits."),
			"total_available":              schemaInt(),
			"max_distance_km":              schemaNumDesc("Distance cap applied around the city centre (25 by default; absent when none applied)."),
			"unpriced_omitted":             schemaIntDesc("Hotels excluded because a requested nightly price limit requires a usable rate."),
			"farther_omitted":              schemaIntDesc("Hotels trvl left out for being farther than max_distance_km. Below 25 km Google is also asked for that radius and withholds farther hotels itself, so the count then covers only what trvl removed."),
			"budget_omitted":               budgetOmittedSchema(),
			"offers":                       schemaArray(accommodationOfferSchema()),
			"rejected_offers":              schemaArray(accommodationOfferSchema()),
			"evidence":                     schemaArray(accommodationEvidenceSchema()),
			"candidates": schemaArray(map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"name":                      schemaString(),
					"hotel_id":                  schemaString(),
					"rating":                    schemaNum(),
					"review_count":              schemaInt(),
					"stars":                     schemaInt(),
					"sources":                   schemaArray(schemaObject()),
					"source_refs":               schemaArray(sourceReferenceSchema()),
					"sources_omitted":           schemaIntDesc("Number of alternative quotes omitted for the reply budget."),
					"headline_provider":         schemaString(),
					"unverified_amenities":      schemaStringArray(),
					"relaxed_amenities":         schemaStringArrayDesc("Requested filters relaxed on the OpenBNB listing."),
					"amenity_match_status":      schemaStringDesc("OpenBNB's match status for requested amenities."),
					"lead_in_price":             schemaNumDesc("Discovery-only property-level price. Do not rank as a final booking quote."),
					"currency":                  schemaString(),
					"address":                   schemaString(),
					"property_type":             schemaString(),
					"booking_url":               schemaString(),
					"price_basis":               schemaString(),
					"price_confidence":          schemaString(),
					"price_provenance":          schemaStringDesc("An unavailable discovery price has no usable quote."),
					"freshness":                 schemaString(),
					"price_warnings":            schemaStringArray(),
					"offer_count":               schemaInt(),
					"matching_offer_count":      schemaInt(),
					"booking_ready_offer_count": schemaInt(),
					"detail_errors":             hotelDetailErrorsSchema(),
				},
			}),
			"provider_statuses": schemaArrayDesc("Per-provider discovery outcome.", searchProviderStatusSchema()),
			"completeness":      schemaObject(),
			"suggestions": schemaArray(map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"action":      schemaString(),
					"description": schemaString(),
					"params":      schemaObject(),
				},
			}),
			"warnings": schemaStringArray(),
			"error":    schemaString(),
		},
		"required": []string{"success", "count", "offers"},
	}
}

func accommodationEvidenceSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"evidence_id":            schemaString(),
			"provider":               schemaString(),
			"status":                 schemaStringDesc("provider_status, missing_hotel_id, rooms_fetch_failed, no_room_offers, criteria_matched, criteria_rejected, reverified_match, or reverified_rejected."),
			"parser_version":         schemaString(),
			"checked_at":             schemaStringDesc("Time trvl checked the provider or room quote."),
			"expires_at":             schemaStringDesc("Time after which this quote should be refreshed before booking advice."),
			"ttl_seconds":            schemaIntDesc("Seconds until the quote should be refreshed."),
			"criteria":               schemaObject(),
			"property_name":          schemaString(),
			"property_id":            schemaString(),
			"offer_id":               schemaString(),
			"room_name":              schemaString(),
			"source_url":             schemaString(),
			"lead_in_price":          schemaNumDesc("Discovery-only property-level price used only for comparison."),
			"lead_in_currency":       schemaString(),
			"verified_nightly_price": schemaNumDesc("Room-level nightly price when exposed."),
			"verified_total_price":   schemaNumDesc("Room-level total stay price when exposed."),
			"taxes_and_fees":         schemaNum(),
			"taxes_fees_included":    schemaBoolDesc("Whether taxes and fees are included in verified_total_price when known."),
			"charge_status":          stayChargeStatusSchema(),
			"currency":               schemaString(),
			"price_basis":            schemaString(),
			"price_confidence":       schemaString(),
			"price_delta":            schemaNumDesc("Difference between comparable verified room price and the discovery/expected price."),
			"price_delta_pct":        schemaNumDesc("Percent difference between comparable verified room price and the discovery/expected price."),
			"criteria_matched":       schemaBool(),
			"occupancy_matched":      schemaBool(),
			"booking_ready":          schemaBool(),
			"final_trip_cost_ready":  schemaBool(),
			"missing_criteria":       schemaStringArray(),
			"unknown_criteria":       schemaStringArray(),
			"warnings":               schemaStringArray(),
			"detail_errors":          schemaStringArray(),
		},
	}
}

// Re-rank by the returned room quotes before applying max_offers. All rates
// here cover one date range. Monthly and flexible dates have separate lists.
func sortStayOffers(offers, rejected []models.AccommodationOffer, candidates []models.HotelResult, opts hotels.HotelSearchOptions, need models.AccommodationNeed) {
	offerSort := opts.Sort
	if offerSort == "total_price" || offerSort == "nightly_price" {
		offerSort = "price"
		if opts.SortOrder == "desc" {
			offerSort = "expensive"
		}
	}
	sortSearchOffers(offers, candidates, offerSort, need)
	sortSearchOffers(rejected, candidates, offerSort, need)
}

func handleSearchAccommodations(ctx context.Context, args map[string]any, elicit ElicitFunc, sampling SamplingFunc, progress ProgressFunc) ([]ContentBlock, interface{}, error) {
	var scopeErr error
	ctx, scopeErr = withRequestSources(ctx, args)
	if scopeErr != nil {
		return nil, nil, scopeErr
	}

	normalizedArgs := normalizeAccommodationSearchArgs(args)
	req, err := buildHotelSearchRequest(normalizedArgs)
	if err != nil {
		return nil, nil, err
	}
	// Unlike a plain hotel listing, the stay planner uses room evidence
	// for both the full stay and each independently priced segment.
	req.Options.EnrichRooms = argBool(normalizedArgs, "enrich_rooms", true)
	// Discovery may compare a longer lease. Room verification keeps the
	// originally requested dates and never consumes an extended quote.
	req.Options.StayTerm = hotels.StayIncludeMonthly
	monthlyLimit := 3
	if _, provided := normalizedArgs["monthly_verification_limit"]; provided {
		monthlyLimit = argInt(normalizedArgs, "monthly_verification_limit", -1)
		if monthlyLimit < 0 || monthlyLimit > 5 || float64(monthlyLimit) != argFloat(normalizedArgs, "monthly_verification_limit", -1) {
			return nil, nil, fmt.Errorf("monthly_verification_limit must be an integer from 0 to 5")
		}
	}

	split, err := parseSplitOptions(normalizedArgs)
	if err != nil {
		return nil, nil, err
	}
	need := accommodationNeedFromHotelSearchRequest(req)
	need = enrichAccommodationNeedFromArgs(need, normalizedArgs)
	if argBool(normalizedArgs, "reverify_only", false) {
		return handleReverifyAccommodation(ctx, req, need, normalizedArgs)
	}
	note := hotelOfferNote(ctx, offerRegistry.Load(), elicit) // #912: ask before searching

	ctx = hotels.WithHotelSearchCache(ctx)
	result, err := runHotelSearch(ctx, req)
	if err != nil {
		return nil, nil, err
	}

	joinSplits := split.start(ctx, req, need, result, monthlyLimit)
	candidateLimit := accommodationCandidateLimit(argInt(normalizedArgs, "max_candidates", 5), len(result.Hotels))
	offerLimit := accommodationOfferLimit(argInt(normalizedArgs, "max_offers", 12))
	includeUnmatched := argBool(normalizedArgs, "include_unmatched", true)
	includeCandidates := argBool(normalizedArgs, "include_candidates", true)
	monthlyNeed, displayLimit := need, candidateLimit
	checkMonthly := monthlyLimit > 0 && need.Rooms <= 1 && hotels.MonthlyStayEligible(need.CheckIn, need.CheckOut)
	if checkMonthly {
		monthlyNeed.MaxTotalPrice, displayLimit = 0, len(result.Hotels)
	}
	discovery, monthly, omittedMonthly := separateMonthlyAlternatives(result.Hotels, monthlyNeed, req.Options.Currency, displayLimit)
	var joinMonthly func()
	if checkMonthly && len(monthly) > 0 {
		joinMonthly = startMonthlyChecks(ctx, monthly, need, req.Options, monthlyLimit)
	}
	// Only an omitted limit allows the initial five checks to expand.
	// The caller's explicit cap and the monthly budget are independent.
	verificationCap := candidateLimit
	if _, explicit := normalizedArgs["max_candidates"]; !explicit {
		verificationCap = maxAccommodationCandidates
	}
	// When no comparable totals exist, prefer properties we can actually
	// verify instead of treating an opaque advertised amount as a stay price.
	candidateSort := req.Options.Sort
	if req.Options.DefaultSort && !slices.ContainsFunc(discovery, func(h models.HotelResult) bool {
		return h.TotalPrice > 0 && h.Currency != "" && h.PriceProvenance != models.PriceUnavailable
	}) {
		candidateSort = ""
	}
	ranked := selectAccommodationCandidateHotels(discovery, verificationCap, need, candidateSort)
	candidateHotels := ranked[:min(candidateLimit, len(ranked))]

	offers := make([]models.AccommodationOffer, 0)
	rejected := make([]models.AccommodationOffer, 0)
	candidates := make([]accommodationCandidate, 0, len(candidateHotels))
	evidence := accommodationEvidenceFromProviderStatuses(need, result.ProviderStatuses, time.Now())
	verifyBatch := func(ctx context.Context, candidateHotels []models.HotelResult) []accommodationVerifyResult {
		total := len(candidateHotels)
		if total == 0 {
			return nil
		}
		perHotel := make([]accommodationVerifyResult, total)
		work := make(chan int)
		var wg sync.WaitGroup
		go func() {
			defer close(work)
			for i := range candidateHotels {
				select {
				case work <- i:
				case <-ctx.Done():
					return
				}
			}
		}()
		workers := accommodationVerifyConcurrency(total)
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := range work {
					hotel := candidateHotels[i]
					var res accommodationVerifyResult
					res.candidate = accommodationCandidateFromHotel(hotel)
					checkedAt := time.Now()
					searchInventoryRooms := roomTypesFromHotelSearchInventory(hotel, need, checkedAt)
					nativeID := hotels.NativeHotelID(hotel)
					entityKey := hotels.GoogleRoomKey(ctx, hotel, req.Options.Rooms)
					if (nativeID == "" && entityKey == "") || !nativeHotelDetailsSelected(ctx) {
						if len(searchInventoryRooms) > 0 {
							roomOffers := accommodationOffersFromRooms(hotel, searchInventoryRooms, need, checkedAt)
							res.candidate.OfferCount = len(roomOffers)
							for _, offer := range roomOffers {
								offer = withAccommodationPriceShockWarning(hotel, offer)
								if offer.CriteriaMatched {
									res.candidate.MatchingOfferCount++
									res.offers = append(res.offers, offer)
									if offer.BookingReadyStatus {
										res.candidate.BookingReadyOfferCount++
									}
									res.evidence = append(res.evidence, accommodationOfferEvidence(need, hotel, offer, "criteria_matched"))
								} else if includeUnmatched {
									res.rejected = append(res.rejected, offer)
									res.evidence = append(res.evidence, accommodationOfferEvidence(need, hotel, offer, "criteria_rejected"))
								}
							}
						} else {
							res.candidate.DetailErrors = append(res.candidate.DetailErrors, hotelDetailError{
								Scope:   "hotel",
								Code:    "missing_hotel_id",
								Message: "no native detail identifier in selected sources; source detail or inventory verification is required",
							})
							res.evidence = append(res.evidence, accommodationCandidateEvidence(need, hotel, res.candidate, "missing_hotel_id", checkedAt))
						}
						perHotel[i] = res
						continue
					}

					roomCtx, cancelRoomLookup := context.WithTimeout(ctx, accommodationRoomLookupTimeout)
					availability, err := getRoomAvailabilityWithOptsFunc(roomCtx, hotels.RoomSearchOptions{
						HotelID:         nativeID,
						GoogleEntityKey: entityKey,
						CheckIn:         req.CheckIn,
						CheckOut:        req.CheckOut,
						Currency:        req.Options.Currency,
						Guests:          req.Options.Guests,
						ChildrenAges:    req.Options.ChildrenAges,
						Rooms:           req.Options.Rooms,
						BookingURL:      hotels.BookingSourceURL(hotel),
						Location:        req.Location,
					})
					cancelRoomLookup()
					if err != nil {
						res.candidate.DetailErrors = append(res.candidate.DetailErrors, newHotelDetailError("rooms", "rooms_fetch_failed", err))
						res.evidence = append(res.evidence, accommodationCandidateEvidence(need, hotel, res.candidate, "rooms_fetch_failed", checkedAt))
						if len(searchInventoryRooms) == 0 {
							perHotel[i] = res
							continue
						}
					}
					rooms := searchInventoryRooms
					if availability != nil {
						res.rooms = availability.Rooms
						rooms = mergeDetailAndSearchInventoryRooms(availability.Rooms, searchInventoryRooms)
					}
					if len(rooms) > 0 {
						roomOffers := accommodationOffersFromRooms(hotel, rooms, need, checkedAt)
						res.candidate.OfferCount = len(roomOffers)
						for _, offer := range roomOffers {
							offer = withAccommodationPriceShockWarning(hotel, offer)
							if offer.CriteriaMatched {
								res.candidate.MatchingOfferCount++
								res.offers = append(res.offers, offer)
								if offer.BookingReadyStatus {
									res.candidate.BookingReadyOfferCount++
								}
								res.evidence = append(res.evidence, accommodationOfferEvidence(need, hotel, offer, "criteria_matched"))
							} else if includeUnmatched {
								res.rejected = append(res.rejected, offer)
								res.evidence = append(res.evidence, accommodationOfferEvidence(need, hotel, offer, "criteria_rejected"))
							}
						}
						if len(roomOffers) == 0 {
							res.evidence = append(res.evidence, accommodationCandidateEvidence(need, hotel, res.candidate, "no_room_offers", checkedAt))
						}
					}
					perHotel[i] = res
				}
			}()
		}
		wg.Wait()
		return perHotel
	}
	// Reuse the initial time budget, never start a second 45-second window.
	deadline := time.Now().Add(accommodationRoomLookupTimeout)
	perHotel := verifyBatch(ctx, candidateHotels)
	if len(candidateHotels) < len(ranked) && ctx.Err() == nil && time.Now().Before(deadline) &&
		!slices.ContainsFunc(perHotel, func(v accommodationVerifyResult) bool { return len(v.offers) > 0 }) {
		refillCtx, cancel := context.WithDeadline(ctx, deadline)
		perHotel = append(perHotel, verifyBatch(refillCtx, ranked[len(candidateHotels):])...)
		cancel()
		candidateHotels = ranked
	}
	for _, res := range perHotel {
		captureSellers(ctx, res.rooms)
		offers = append(offers, res.offers...)
		rejected = append(rejected, res.rejected...)
		evidence = append(evidence, res.evidence...)
		if includeCandidates {
			candidates = append(candidates, res.candidate)
		}
	}

	captureHotels(ctx, req, result.Hotels)
	captureSellers(ctx, offers, rejected)
	sortStayOffers(offers, rejected, candidateHotels, req.Options, need)
	allMatched := offers
	offersLimited := len(offers) > offerLimit || len(rejected) > offerLimit
	if len(offers) > offerLimit {
		offers = offers[:offerLimit]
	}
	if len(rejected) > offerLimit {
		rejected = rejected[:offerLimit]
	}

	var monthlyStats *monthlyVerification
	if joinMonthly != nil {
		joinMonthly()
		monthly, omittedMonthly, monthlyStats = finishMonthlyChecks(monthly, need, req.Options, candidateLimit)
	}
	resp := accommodationSearchResponse{
		MonthlyVerification:        monthlyStats,
		Success:                    result.Success,
		Need:                       need,
		Count:                      len(offers),
		MatchingCount:              len(offers),
		CandidateCount:             len(candidateHotels),
		MonthlyAlternatives:        monthly,
		MonthlyAlternativesOmitted: omittedMonthly,
		TotalAvailable:             result.Count,
		Offers:                     offers,
		RejectedOffers:             rejected,
		Candidates:                 candidates,
		Evidence:                   evidence,
		searchMetadata:             result.SearchMetadata,
		ProviderStatuses:           result.ProviderStatuses,
		Completeness:               result.Completeness,
		Suggestions:                staySuggestions(ctx, "search_accommodations", args, result, req.Options),
		Warnings:                   accommodationSearchWarnings(result, offers, rejected, evidence, len(candidateHotels)),
		MaxDistanceKm:              result.MaxDistanceKm,
		UnpricedOmitted:            result.UnpricedOmitted,
		FartherOmitted:             result.FartherOmitted,
		Error:                      result.Error,
	}
	if joinSplits != nil {
		joinSplits(&resp, allMatched)
	}
	if offersLimited {
		resp.Warnings = append(resp.Warnings, "offer_limit_reached")
	}
	if len(discovery) > len(candidateHotels) && (len(candidateHotels) == candidateLimit || len(candidateHotels) == verificationCap) {
		resp.Warnings = append(resp.Warnings, "candidate_limit_reached")
	}
	for _, offer := range offers {
		if offer.BookingReadyStatus {
			resp.BookingReadyCount++
		}
		if offer.FinalTripCostReadyStatus {
			resp.FinalTripCostReadyCount++
		}
	}

	summary := accommodationSearchSummary(resp)
	// Best-effort destination intelligence on the default search path: a plain
	// hotel search returns weather, safety, holidays, currency, and country
	// facts inline, with no extra switch. Silent degrade — never blocks search.
	resp.Destination = enrichDestination(ctx, req.Location, models.DateRange{CheckIn: req.CheckIn, CheckOut: req.CheckOut})
	keepResults(ctx, "offers", resp.Offers)
	keepResults(ctx, "rejected_offers", resp.RejectedOffers)
	keepResults(ctx, "monthly_alternatives", resp.MonthlyAlternatives)
	keepResults(ctx, "split_stays", resp.SplitStays)
	content, structured, err := fitAccommodationReply(resp, summary)
	return withOfferNote(note, content), structured, err
}

func handleReverifyAccommodation(ctx context.Context, req hotelSearchRequest, need models.AccommodationNeed, args map[string]any) ([]ContentBlock, interface{}, error) {
	detailCtx, detailArgs, ref, detailErr := prepareHotelDetail(ctx, args)
	if detailErr != nil {
		return nil, nil, detailErr
	}
	ctx, args = detailCtx, detailArgs

	hotelID := strings.TrimSpace(argString(args, "hotel_id"))
	if hotelID == "" && ref == nil {
		return nil, nil, fmt.Errorf("hotel_id or source_ref is required when reverify_only is true")
	}

	propertyName := strings.TrimSpace(argString(args, "property_name"))
	if propertyName == "" {
		propertyName = hotelID
	}
	expectedCurrency := strings.ToUpper(strings.TrimSpace(argString(args, "expected_currency")))
	if expectedCurrency == "" {
		expectedCurrency = need.Currency
	}
	hotel := models.HotelResult{
		Name:            propertyName,
		HotelID:         hotelID,
		BookingURL:      strings.TrimSpace(argString(args, "booking_url")),
		Price:           argFloat(args, "expected_total_price", 0),
		Currency:        expectedCurrency,
		PriceBasis:      models.PriceBasisRoomTotal,
		PriceConfidence: models.PriceConfidenceRoomLevel,
	}
	if ref != nil {
		hotel.SourceRefs = []models.SourceRef{*ref}
	}
	if hotel.Currency == "" {
		hotel.Currency = req.Options.Currency
	}

	// Here BookingURL is the caller's own page for the hotel; keep it only
	// when the room fetch accepts it, so a bad one cannot abort the lookup.
	reverifyBookingURL := hotel.BookingURL
	if !hotels.IsBookingRoomsURL(reverifyBookingURL) {
		reverifyBookingURL = ""
	}
	checkedAt := time.Now()
	candidate := accommodationCandidateFromHotel(hotel)
	roomCtx, cancelRoomLookup := context.WithTimeout(ctx, accommodationReverifyRoomLookupTimeout)
	var availability *hotels.RoomAvailability
	var err error
	if ref != nil && ref.Source == "google_hotels" && ref.Namespace == googleEntityNS {
		// Seller minima cannot verify a particular unit for rebooking.
		err = fmt.Errorf("use get_details with the Google entity reference for seller rates; room-level reverification requires a hotel ID")
	} else if ref != nil && ref.Source != "google_hotels" {
		hotel, availability, err = reverifySourceHotel(roomCtx, hotel, req, need, checkedAt)
		candidate = accommodationCandidateFromHotel(hotel)
	} else {
		availability, err = getRoomAvailabilityWithOptsFunc(roomCtx, hotels.RoomSearchOptions{
			HotelID:      hotelID,
			CheckIn:      req.CheckIn,
			CheckOut:     req.CheckOut,
			Currency:     req.Options.Currency,
			Guests:       req.Options.Guests,
			ChildrenAges: req.Options.ChildrenAges,
			Rooms:        req.Options.Rooms,
			BookingURL:   reverifyBookingURL,
			Location:     req.Location,
		})
	}
	cancelRoomLookup()
	if err != nil {
		candidate.DetailErrors = append(candidate.DetailErrors, newHotelDetailError("rooms", "rooms_fetch_failed", err))
		resp := accommodationSearchResponse{
			Success:        false,
			Need:           need,
			CandidateCount: 1,
			Candidates:     []accommodationCandidate{candidate},
			Evidence:       []models.AccommodationEvidence{accommodationCandidateEvidence(need, hotel, candidate, "rooms_fetch_failed", checkedAt)},
			Warnings:       []string{"reverified_before_booking_handoff", "room_level_reverify_failed"},
			Error:          err.Error(),
		}
		return fitAccommodationReply(resp, accommodationSearchSummary(resp))
	}

	var rooms []hotels.RoomType
	if availability != nil {
		rooms = availability.Rooms
	}
	roomOffers := accommodationOffersFromRooms(hotel, rooms, need, checkedAt)
	captureHotels(ctx, req, []models.HotelResult{hotel})
	captureSellers(ctx, rooms)
	candidate.OfferCount = len(roomOffers)
	offerID := strings.TrimSpace(argString(args, "offer_id"))
	roomName := strings.ToLower(strings.TrimSpace(argString(args, "room_name")))
	selectorSet := offerID != "" || roomName != ""

	offers := make([]models.AccommodationOffer, 0, len(roomOffers))
	rejected := make([]models.AccommodationOffer, 0, len(roomOffers))
	evidence := make([]models.AccommodationEvidence, 0, len(roomOffers)+1)
	for _, offer := range roomOffers {
		if selectorSet && !accommodationOfferMatchesSelector(offer, offerID, roomName) {
			continue
		}
		offer = withAccommodationPriceShockWarning(hotel, offer)
		status := "reverified_rejected"
		if offer.CriteriaMatched {
			status = "reverified_match"
			candidate.MatchingOfferCount++
			if offer.BookingReadyStatus {
				candidate.BookingReadyOfferCount++
			}
			offers = append(offers, offer)
		} else {
			rejected = append(rejected, offer)
		}
		evidence = append(evidence, accommodationOfferEvidence(need, hotel, offer, status))
	}
	if len(roomOffers) == 0 {
		candidate.DetailErrors = append(candidate.DetailErrors, hotelDetailError{
			Scope:   "rooms",
			Code:    "no_room_offers",
			Message: "no room-level accommodation offers were returned during reverify",
		})
		evidence = append(evidence, accommodationCandidateEvidence(need, hotel, candidate, "no_room_offers", checkedAt))
	} else if selectorSet && len(offers)+len(rejected) == 0 {
		candidate.DetailErrors = append(candidate.DetailErrors, hotelDetailError{
			Scope:   "rooms",
			Code:    "reverify_offer_not_found",
			Message: "requested offer_id or room_name was not present in refreshed room availability",
		})
		evidence = append(evidence, accommodationCandidateEvidence(need, hotel, candidate, "reverify_offer_not_found", checkedAt))
	}

	sortStayOffers(offers, rejected, []models.HotelResult{hotel}, req.Options, need)
	resp := accommodationSearchResponse{
		Success:        availability == nil || availability.Success,
		Need:           need,
		Count:          len(offers),
		MatchingCount:  len(offers),
		CandidateCount: 1,
		TotalAvailable: 1,
		Offers:         offers,
		RejectedOffers: rejected,
		Candidates:     []accommodationCandidate{candidate},
		Evidence:       evidence,
		Warnings:       reverifiedAccommodationWarnings(offers, rejected, evidence, selectorSet),
	}
	for _, offer := range offers {
		if offer.BookingReadyStatus {
			resp.BookingReadyCount++
		}
		if offer.FinalTripCostReadyStatus {
			resp.FinalTripCostReadyCount++
		}
	}

	return fitAccommodationReply(resp, accommodationSearchSummary(resp))
}

// accommodationReplyRow is one row the reply budget may drop: an offer (with
// its evidence) or an evidence row that belongs to no offer.
type accommodationReplyRow struct {
	split      int // one based, always trim a whole pair
	monthly    int // one based, a longer lease outside the offer ledger
	candidate  int // one based, for alternative sources dropped before room offers
	offer      models.AccommodationOffer
	matched    bool
	evidenceAt int // index into the full evidence list; -1 for an offer row
}

// fitAccommodationReply sends resp within the 50 KB reply budget. Evidence
// for offers outside the reply never ships: the ledger covers what the reply
// shows. When the budget cuts, rejected offers go first, then monthly rows and matched offers
// from the tail, each with its evidence, then the evidence rows that repeat
// provider_statuses or a candidate's detail_errors. The best matched offer
// and the candidates always stay. summary describes the full result.
func fitAccommodationReply(resp accommodationSearchResponse, summary string) ([]ContentBlock, any, error) {
	rows := make([]accommodationReplyRow, 0, len(resp.Offers)+len(resp.RejectedOffers)+len(resp.Evidence))
	pinned := false
	for i, o := range resp.Offers {
		rows = append(rows, accommodationReplyRow{offer: o, matched: true, evidenceAt: -1})
		if i == 0 {
			pinned = true
			// Unattached evidence sits right after the best offer, so it is the
			// last thing dropped.
			for j, e := range resp.Evidence {
				if e.OfferID == "" {
					rows = append(rows, accommodationReplyRow{evidenceAt: j})
				}
			}
		}
	}
	if !pinned {
		for j, e := range resp.Evidence {
			if e.OfferID == "" {
				rows = append(rows, accommodationReplyRow{evidenceAt: j})
			}
		}
	}
	// Preserve the rental shortlist ahead of already-rejected rooms,
	// while keeping matched exact-date offers first.
	for i := range resp.MonthlyAlternatives {
		rows = append(rows, accommodationReplyRow{monthly: i + 1})
	}
	for i := range resp.SplitStays {
		rows = append(rows, accommodationReplyRow{split: i + 1})
	}
	for _, o := range resp.RejectedOffers {
		rows = append(rows, accommodationReplyRow{offer: o, evidenceAt: -1})
	}
	// Trim alternate discovery quotes before sacrificing verified offers.
	// Round-robin order keeps at least the first quote for each candidate longer.
	for rank := 0; ; rank++ {
		added := false
		for i, c := range resp.Candidates {
			if rank < len(c.Sources) {
				rows = append(rows, accommodationReplyRow{candidate: i + 1})
				added = true
			}
		}
		if !added {
			break
		}
	}
	totalOffers := len(resp.Offers) + len(resp.RejectedOffers)
	best := func(r accommodationReplyRow) bool {
		return r.monthly == 1 && !pinned && len(resp.Candidates) == 0 ||
			pinned && r.matched && r.offer.OfferID == resp.Offers[0].OfferID
	}

	drop := dropTail(best)
	trim := func(rows []accommodationReplyRow) ([]accommodationReplyRow, bool) {
		// A pair may be the only result and carry long original URLs. Omit
		// it whole rather than returning a truncated booking reference.
		if len(rows) == 1 && rows[0].split > 0 {
			return nil, true
		}
		return drop(rows)
	}
	return fitSearchReply(rows, trim, func(shown []accommodationReplyRow, trimmed bool) (string, any) {
		view := resp
		view.SplitStays = nil
		view.MonthlyAlternatives = nil
		view.MonthlyAlternativesOmitted += len(resp.MonthlyAlternatives)
		view.Candidates = append([]accommodationCandidate(nil), resp.Candidates...)
		for i := range view.Candidates {
			c := &view.Candidates[i]
			c.SourcesOmitted += len(c.Sources)
			c.Sources = c.Sources[:0]
		}
		view.Offers = make([]models.AccommodationOffer, 0)
		view.RejectedOffers = make([]models.AccommodationOffer, 0)
		view.BookingReadyCount, view.FinalTripCostReadyCount = 0, 0
		keptOffer, keptEvidence := map[string]bool{}, map[int]bool{}
		for _, r := range shown {
			switch {
			case r.split > 0:
				view.SplitStays = append(view.SplitStays, resp.SplitStays[r.split-1])
			case r.monthly > 0:
				view.MonthlyAlternatives = append(view.MonthlyAlternatives, resp.MonthlyAlternatives[r.monthly-1])
				view.MonthlyAlternativesOmitted--
			case r.candidate > 0:
				c := &view.Candidates[r.candidate-1]
				c.Sources = c.Sources[:len(c.Sources)+1]
				c.SourcesOmitted--
			case r.evidenceAt >= 0:
				keptEvidence[r.evidenceAt] = true
			case r.matched:
				keptOffer[r.offer.OfferID] = true
				view.Offers = append(view.Offers, r.offer)
				if r.offer.BookingReadyStatus {
					view.BookingReadyCount++
				}
				if r.offer.FinalTripCostReadyStatus {
					view.FinalTripCostReadyCount++
				}
			default:
				keptOffer[r.offer.OfferID] = true
				view.RejectedOffers = append(view.RejectedOffers, r.offer)
			}
		}
		view.Evidence = make([]models.AccommodationEvidence, 0, len(resp.Evidence))
		for i, e := range resp.Evidence {
			if keptEvidence[i] || (e.OfferID != "" && keptOffer[e.OfferID]) {
				view.Evidence = append(view.Evidence, e)
			}
		}
		view.Count, view.MatchingCount = len(view.Offers), len(view.Offers)
		if !trimmed {
			return splitSummary(summary, view), view
		}
		shownOffers := len(view.Offers) + len(view.RejectedOffers)
		view.BudgetOmitted = totalOffers - shownOffers
		note := summary
		if len(view.MonthlyAlternatives) < len(resp.MonthlyAlternatives) {
			if len(view.MonthlyAlternatives) == 0 {
				note = accommodationSearchSummary(view)
			}
			note += " Some monthly alternatives were omitted to fit the reply budget."
		} else if view.BudgetOmitted == 0 {
			note += " Some candidate quotes or evidence were omitted to fit the reply budget."
		}
		note = splitSummary(note, view)
		if view.BudgetOmitted == 0 {
			return note, view
		}
		return note + budgetNote(shownOffers, totalOffers, "offers", "max_candidates or max_offers"), view
	})
}
