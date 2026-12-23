package mcp

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func accommodationOfferMatchesSelector(offer models.AccommodationOffer, offerID, roomName string) bool {
	if offerID != "" && strings.EqualFold(strings.TrimSpace(offer.OfferID), offerID) {
		return true
	}
	if roomName != "" && strings.Contains(strings.ToLower(strings.TrimSpace(offer.RoomName)), roomName) {
		return true
	}
	return offerID == "" && roomName == ""
}

func accommodationEvidenceFromProviderStatuses(need models.AccommodationNeed, statuses []models.ProviderStatus, checkedAt time.Time) []models.AccommodationEvidence {
	if len(statuses) == 0 {
		return nil
	}
	evidence := make([]models.AccommodationEvidence, 0, len(statuses))
	for _, status := range statuses {
		provider := firstNonEmpty(status.ID, status.Name)
		expiresAt, ttlSeconds := accommodationEvidenceTTL(provider, checkedAt)
		detailErrors := []string(nil)
		if status.Error != "" {
			detailErrors = append(detailErrors, status.Error)
		}
		evidence = append(evidence, models.AccommodationEvidence{
			EvidenceID:    accommodationEvidenceID("provider", provider, status.Status),
			Provider:      provider,
			Status:        "provider_status",
			ParserVersion: models.AccommodationEvidenceParserVersion,
			CheckedAt:     checkedAt,
			ExpiresAt:     expiresAt,
			TTLSeconds:    ttlSeconds,
			Criteria:      need,
			DetailErrors:  detailErrors,
			Warnings:      providerStatusEvidenceWarnings(status),
		})
	}
	return evidence
}

func providerStatusEvidenceWarnings(status models.ProviderStatus) []string {
	switch strings.ToLower(strings.TrimSpace(status.Status)) {
	case "", "ok", "checked_hit":
		return nil
	default:
		return []string{"provider_status_" + strings.ToLower(strings.TrimSpace(status.Status))}
	}
}

func accommodationCandidateEvidence(need models.AccommodationNeed, hotel models.HotelResult, candidate accommodationCandidate, status string, checkedAt time.Time) models.AccommodationEvidence {
	provider := accommodationHotelProvider(hotel)
	expiresAt, ttlSeconds := accommodationEvidenceTTL(provider, checkedAt)
	return models.AccommodationEvidence{
		EvidenceID:      accommodationEvidenceID("candidate", candidate.HotelID, candidate.Name, status),
		Provider:        provider,
		Status:          status,
		ParserVersion:   models.AccommodationEvidenceParserVersion,
		CheckedAt:       checkedAt,
		ExpiresAt:       expiresAt,
		TTLSeconds:      ttlSeconds,
		Criteria:        need,
		PropertyName:    candidate.Name,
		PropertyID:      candidate.HotelID,
		SourceURL:       candidate.BookingURL,
		LeadInPrice:     candidate.LeadInPrice,
		LeadInCurrency:  candidate.Currency,
		PriceBasis:      candidate.PriceBasis,
		PriceConfidence: candidate.PriceConfidence,
		Warnings:        append([]string(nil), candidate.PriceWarnings...),
		DetailErrors:    accommodationDetailErrorStrings(candidate.DetailErrors),
	}
}

func accommodationOfferEvidence(need models.AccommodationNeed, hotel models.HotelResult, offer models.AccommodationOffer, status string) models.AccommodationEvidence {
	provider := accommodationEvidenceProvider(hotel, offer)
	expiresAt, ttlSeconds := accommodationEvidenceTTL(provider, offer.CheckedAt)
	priceDelta, priceDeltaPct, _ := accommodationPriceDelta(hotel, offer)
	return models.AccommodationEvidence{
		EvidenceID:           accommodationEvidenceID("offer", offer.PropertyID, offer.OfferID, status),
		Provider:             provider,
		Status:               status,
		ParserVersion:        models.AccommodationEvidenceParserVersion,
		CheckedAt:            offer.CheckedAt,
		ExpiresAt:            expiresAt,
		TTLSeconds:           ttlSeconds,
		Criteria:             need,
		PropertyName:         offer.PropertyName,
		PropertyID:           offer.PropertyID,
		OfferID:              offer.OfferID,
		RoomName:             offer.RoomName,
		SourceURL:            offer.ProviderURL,
		LeadInPrice:          hotel.Price,
		LeadInCurrency:       hotel.Currency,
		VerifiedNightlyPrice: offer.NightlyPrice,
		VerifiedTotalPrice:   offer.TotalPrice,
		TaxesAndFees:         offer.TaxesAndFees,
		TaxesFeesIncluded:    offer.TaxesFeesIncluded,
		ChargeStatus:         offer.ChargeStatus,
		Currency:             offer.Currency,
		PriceBasis:           offer.PriceBasis,
		PriceConfidence:      offer.PriceConfidence,
		PriceDelta:           priceDelta,
		PriceDeltaPct:        priceDeltaPct,
		CriteriaMatched:      offer.CriteriaMatched,
		OccupancyMatched:     offer.OccupancyMatched,
		BookingReady:         offer.BookingReadyStatus,
		FinalTripCostReady:   offer.FinalTripCostReadyStatus,
		MissingCriteria:      append([]string(nil), offer.MissingCriteria...),
		UnknownCriteria:      append([]string(nil), offer.UnknownCriteria...),
		Warnings:             append([]string(nil), offer.Warnings...),
	}
}

func accommodationEvidenceProvider(hotel models.HotelResult, offer models.AccommodationOffer) string {
	return firstNonEmpty(offer.Provider, accommodationHotelProvider(hotel))
}

// accommodationHotelProvider credits the provider whose quote is the headline
// price; cheapest_source can name a cheaper, less trusted quote.
func accommodationHotelProvider(hotel models.HotelResult) string {
	if hotel.HeadlineProvider != "" {
		return hotel.HeadlineProvider
	}
	if len(hotel.Sources) > 0 && hotel.Sources[0].Provider != "" {
		return hotel.Sources[0].Provider
	}
	return "google_hotels"
}

func accommodationEvidenceTTL(provider string, checkedAt time.Time) (time.Time, int) {
	if checkedAt.IsZero() {
		checkedAt = time.Now()
	}
	profile := models.SourceProfileFor(provider)
	minutes := profile.LiveMinutes
	if minutes <= 0 {
		minutes = 60
	}
	ttlSeconds := minutes * 60
	return checkedAt.Add(time.Duration(ttlSeconds) * time.Second), ttlSeconds
}

func withAccommodationPriceShockWarning(hotel models.HotelResult, offer models.AccommodationOffer) models.AccommodationOffer {
	_, pct, ok := accommodationPriceDelta(hotel, offer)
	if !ok {
		return offer
	}
	if pct > 30 {
		offer.Warnings = appendUniqueStringMCP(offer.Warnings, models.AccommodationWarningPriceShock)
	}
	return offer
}

func accommodationPriceDelta(hotel models.HotelResult, offer models.AccommodationOffer) (float64, float64, bool) {
	if hotel.Price <= 0 {
		return 0, 0, false
	}
	if hotel.Currency != "" && offer.Currency != "" && !strings.EqualFold(hotel.Currency, offer.Currency) {
		return 0, 0, false
	}
	verified := offer.TotalPrice
	switch hotel.PriceBasis {
	case "", models.PriceBasisLeadIn, models.PriceBasisRoomNightly:
		if offer.NightlyPrice > 0 {
			verified = offer.NightlyPrice
		}
	}
	if verified <= 0 {
		return 0, 0, false
	}
	delta := verified - hotel.Price
	return delta, delta / hotel.Price * 100, true
}

func accommodationDetailErrorStrings(errors []hotelDetailError) []string {
	if len(errors) == 0 {
		return nil
	}
	out := make([]string, 0, len(errors))
	for _, err := range errors {
		if err.Code != "" && err.Message != "" {
			out = append(out, err.Code+": "+err.Message)
		} else if err.Message != "" {
			out = append(out, err.Message)
		} else if err.Code != "" {
			out = append(out, err.Code)
		}
	}
	return out
}

func accommodationEvidenceID(parts ...string) string {
	values := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.ToLower(strings.TrimSpace(part))
		if part == "" {
			continue
		}
		values = append(values, strings.Join(strings.Fields(part), "_"))
	}
	return strings.Join(values, "|")
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func appendUniqueStringMCP(values []string, value string) []string {
	if value == "" {
		return values
	}
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}

func normalizeAccommodationSearchArgs(args map[string]any) map[string]any {
	out := make(map[string]any, len(args)+3)
	for k, v := range args {
		out[k] = v
	}
	if argBool(out, "free_cancellation_required", false) {
		if _, ok := out["free_cancellation"]; !ok {
			out["free_cancellation"] = true
		}
	}
	if argBool(out, "must_have_washing_machine", false) {
		out["amenities"] = appendAccommodationSearchAmenity(out["amenities"], "washing machine")
	}
	children := argIntSlice(out, "children_ages")
	adults := argInt(out, "adults", 0)
	if _, ok := out["guests"]; !ok && adults > 0 {
		out["guests"] = adults + len(children)
	}
	accommodationType := strings.TrimSpace(argString(out, "accommodation_type"))
	if accommodationType == "" {
		return out
	}
	normalizedType := accommodationTypeFromString(accommodationType)
	if _, ok := out["room_type"]; !ok {
		switch normalizedType {
		case models.AccommodationTypeEntireApartment:
			out["room_type"] = "entire_home"
		case models.AccommodationTypePrivateRoom:
			out["room_type"] = "private_room"
		case models.AccommodationTypeSharedRoom, models.AccommodationTypeHostelBed:
			out["room_type"] = "shared_room"
		case models.AccommodationTypeHotelRoom:
			out["room_type"] = "hotel_room"
		}
	}
	if _, ok := out["property_type"]; !ok {
		switch normalizedType {
		case models.AccommodationTypeEntireApartment:
			out["property_type"] = "apartment"
		case models.AccommodationTypeHostelBed:
			out["property_type"] = "hostel"
		case models.AccommodationTypeVilla:
			out["property_type"] = "villa"
		case models.AccommodationTypeHotelRoom:
			out["property_type"] = "hotel"
		}
	}
	return out
}

func enrichAccommodationNeedFromArgs(need models.AccommodationNeed, args map[string]any) models.AccommodationNeed {
	if adults := argInt(args, "adults", 0); adults > 0 {
		need.Adults = adults
	}
	if value := strings.TrimSpace(argString(args, "accommodation_type")); value != "" {
		need.AccommodationType = accommodationTypeFromString(value)
	}
	if preferred := argStringSlice(args, "preferred_amenities"); len(preferred) > 0 {
		need.PreferredAmenities = preferred
	}
	if neighborhoods := argStringSlice(args, "neighborhoods"); len(neighborhoods) > 0 {
		need.Neighborhoods = neighborhoods
	}
	if maxTotal := argFloat(args, "max_total_price", 0); maxTotal > 0 {
		need.MaxTotalPrice = maxTotal
	}
	if stars := argInt(args, "min_stars", argInt(args, "stars", 0)); stars > 0 {
		need.MinStars = stars
	}
	if argBool(args, "must_have_washing_machine", false) {
		need.RequiredAmenities = appendUniqueStringMCP(need.RequiredAmenities, "washing machine")
	}
	return need
}

func appendAccommodationSearchAmenity(value any, amenity string) any {
	amenity = strings.TrimSpace(amenity)
	if amenity == "" {
		return value
	}
	switch current := value.(type) {
	case string:
		if strings.TrimSpace(current) == "" {
			return amenity
		}
		for _, part := range strings.Split(current, ",") {
			if strings.EqualFold(strings.TrimSpace(part), amenity) {
				return current
			}
		}
		return current + "," + amenity
	case []string:
		for _, part := range current {
			if strings.EqualFold(strings.TrimSpace(part), amenity) {
				return current
			}
		}
		return append(current, amenity)
	case []any:
		for _, part := range current {
			if s, ok := part.(string); ok && strings.EqualFold(strings.TrimSpace(s), amenity) {
				return current
			}
		}
		return append(current, amenity)
	default:
		return amenity
	}
}

func accommodationCandidateFromHotel(hotel models.HotelResult) accommodationCandidate {
	candidate := accommodationCandidate{
		Sources:              append([]models.PriceSource(nil), hotel.Sources...),
		UnverifiedAmenities:  append([]string(nil), hotel.UnverifiedAmenities...),
		SourceRefs:           append([]models.SourceRef(nil), hotel.SourceRefs...),
		HeadlineProvider:     hotel.HeadlineProvider,
		Name:                 hotel.Name,
		HotelID:              hotel.HotelID,
		HostelworldInventory: hotel.HostelworldInventory,
		Rating:               hotel.Rating,
		ReviewCount:          hotel.ReviewCount,
		Stars:                hotel.Stars,
		NightlyPrice:         hotel.NightlyPrice, TotalPrice: hotel.TotalPrice,
		PriceScope: hotel.PriceScope, PriceDerived: hotel.PriceDerived,
		LeadInPrice:     hotel.Price,
		Currency:        hotel.Currency,
		Address:         hotel.Address,
		PropertyType:    hotel.PropertyType,
		BookingURL:      hotel.BookingURL,
		PriceBasis:      hotel.PriceBasis,
		PriceConfidence: hotel.PriceConfidence,
		PriceProvenance: hotel.PriceProvenance,
		Freshness:       hotel.Freshness,
		PriceWarnings:   append([]string(nil), hotel.PriceWarnings...),
	}
	if hotel.PriceProvenance == models.PriceUnavailable || (hotel.Price <= 0 && hotel.TotalPrice <= 0 && hotel.NightlyPrice <= 0) {
		candidate.PriceProvenance = models.PriceUnavailable
		candidate.LeadInPrice, candidate.NightlyPrice, candidate.TotalPrice = 0, 0, 0
		candidate.PriceWarnings = appendUniqueStringMCP(candidate.PriceWarnings, models.PriceWarningNoUsableQuote)
	}
	for _, d := range hotel.SourceDetails {
		if d.Source == "openbnb" {
			candidate.RelaxedAmenities = append([]string(nil), d.RelaxedAmenities...)
			candidate.AmenityMatchStatus = d.AmenityMatchStatus
			break
		}
	}
	return candidate
}

func accommodationCandidateLimit(requested, available int) int {
	if requested <= 0 {
		return available
	}
	return min(requested, available)
}

func propertyEstimate(n models.AccommodationNeed, o models.AccommodationOffer) bool {
	return o.InventoryCompleteness == models.RoomInventoryCompletenessPropertyLevelOnly &&
		o.OccupancyMatched && len(o.MissingCriteria) == 0 && len(o.UnknownCriteria) == 1 && o.UnknownCriteria[0] == "room_inventory" &&
		o.Currency != "" && (o.TotalPrice > 0 || o.NightlyPrice > 0 || o.LeadInPrice > 0) &&
		n.AccommodationType == "" && n.MinBedrooms == 0 && n.MinBathrooms == 0 && n.MinBeds == 0 &&
		len(n.RequiredAmenities) == 0 && !n.MustHaveKitchen && !n.MustHaveWifi && !n.MustHaveWorkspace &&
		!n.BreakfastRequired && !n.RefundableRequired && !n.FreeCancellationRequired && n.MaxTotalPrice == 0
}

func countMatched(offers []models.AccommodationOffer) int {
	n := 0
	for _, o := range offers {
		if o.CriteriaMatched {
			n++
		}
	}
	return n
}

func selectAccommodationCandidateHotels(hotels []models.HotelResult, limit int, need models.AccommodationNeed, order ...string) []models.HotelResult {
	if limit <= 0 || len(hotels) == 0 {
		return nil
	}
	candidates := make([]models.HotelResult, 0, len(hotels))
	for _, hotel := range hotels {
		// Enforce min_stars in stage-2 selection. Only drop properties whose
		// star rating is known AND below the minimum; properties with an
		// unrated stars value (0) are kept because we cannot prove they fail
		// the filter — over-pruning would silently hide valid candidates such
		// as apartments that legitimately carry no star rating.
		if need.MinStars > 0 && hotel.Stars > 0 && hotel.Stars < need.MinStars {
			continue
		}
		candidates = append(candidates, hotel)
	}
	if len(candidates) == 0 {
		return nil
	}
	// Preserve explicit discovery order among priced properties. Missing
	// quotes always come last, even when a Google ID supports room lookup.
	explicit := len(order) > 0 && order[0] != ""
	sort.SliceStable(candidates, func(i, j int) bool {
		left, right := candidates[i], candidates[j]
		a, b := accommodationQuoteRank(left, need), accommodationQuoteRank(right, need)
		if explicit {
			return a > 0 && b == 0
		}
		if a != b {
			return a > b
		}
		leftScore := accommodationVerificationCandidateScore(left, need)
		rightScore := accommodationVerificationCandidateScore(right, need)
		if leftScore != rightScore {
			return leftScore > rightScore
		}
		if left.ComparablePrice > 0 != (right.ComparablePrice > 0) {
			return left.ComparablePrice > 0
		}
		if left.ComparablePrice <= 0 && !strings.EqualFold(left.Currency, right.Currency) {
			return strings.ToUpper(left.Currency) < strings.ToUpper(right.Currency)
		}
		leftPrice, rightPrice := left.PriceForRanking(), right.PriceForRanking()
		if (leftPrice > 0) != (rightPrice > 0) {
			return leftPrice > 0
		}
		return leftPrice > 0 && rightPrice > 0 && leftPrice < rightPrice
	})
	if limit > len(candidates) {
		limit = len(candidates)
	}
	return candidates[:limit]
}

// Compare price evidence before lookup bonuses. A room quote for the stay
// outranks a dated estimate, which outranks a price of unknown unit.
func accommodationQuoteRank(h models.HotelResult, need models.AccommodationNeed) int {
	if h.PriceProvenance == models.PriceUnavailable {
		return 0
	}
	for _, r := range h.RoomTypes {
		if (r.CheckIn != "" && need.CheckIn != "" && r.CheckIn != need.CheckIn) ||
			(r.CheckOut != "" && need.CheckOut != "" && r.CheckOut != need.CheckOut) ||
			(r.Adults != nil && need.Adults > 0 && *r.Adults != need.Adults) ||
			(r.Rooms != nil && need.Rooms > 0 && *r.Rooms != need.Rooms) {
			continue
		}
		if r.Currency != "" && (r.Price > 0 || r.NightlyPrice > 0 || r.TotalPrice > 0) &&
			r.MatchConfidence != models.RoomInventoryMatchPropertyLevelOnly && r.PriceBasis != models.PriceBasisLeadIn &&
			(r.PriceConfidence == models.PriceConfidenceRoomLevel || r.PriceConfidence == models.PriceConfidenceVerified) {
			return 3
		}
	}
	if h.Price <= 0 && h.NightlyPrice <= 0 && h.TotalPrice <= 0 {
		return 0
	}
	if h.PriceBasis != models.PriceBasisLeadIn &&
		(h.PriceConfidence == models.PriceConfidenceVerified || h.PriceConfidence == models.PriceConfidenceRoomLevel) {
		return 3
	}
	if h.NightlyPrice > 0 || h.TotalPrice > 0 {
		return 2
	}
	return 1
}

func accommodationVerificationCandidateScore(hotel models.HotelResult, need models.AccommodationNeed) int {
	score := 0
	if need.AccommodationType != "" {
		if evidenceType := hotelAccommodationEvidenceType(hotel); evidenceType != "" {
			if evidenceType == need.AccommodationType {
				score += 100
			} else {
				score -= 100
			}
		}
	}
	// A resolvable ID is a tie-break within a price tier. Count it once.
	if accommodationHotelIDSupportsRoomLookup(hotel) {
		score += 20
	} else if strings.TrimSpace(hotel.HotelID) != "" {
		score += 10
	}
	// Score the URL that the room lookup will actually use, not the user-facing
	// primary. selectPrimaryHotelSource overwrites hotel.BookingURL with the
	// cheapest source (often Agoda/Google), which would under-score a hotel that
	// genuinely carries a Booking.com source among hotel.Sources — the only
	// source that yields exact room matches. Under-scoring drops it below the
	// top-N candidate pool, so the room lookup never runs on it (defect 2, #277).
	roomLookupURL := accommodationRoomLookupBookingURL(hotel)
	if accommodationBookingURLSupportsRoomLookup(roomLookupURL) {
		score += 60
	} else if strings.TrimSpace(roomLookupURL) != "" {
		score += 15
	}
	bestRoomScore := 0
	for _, room := range hotel.RoomTypes {
		if roomScore := accommodationSearchRoomTrustScore(room); roomScore > bestRoomScore {
			bestRoomScore = roomScore
		}
	}
	score += bestRoomScore
	switch hotel.PriceConfidence {
	case models.PriceConfidenceVerified:
		score += 30
	case models.PriceConfidenceRoomLevel:
		score += 20
	case models.PriceConfidenceUnverified:
		score -= 20
	}
	switch hotel.PriceBasis {
	case models.PriceBasisTaxInclusiveTotal:
		score += 20
	case models.PriceBasisRoomTotal:
		score += 15
	case models.PriceBasisRoomNightly:
		score += 10
	case models.PriceBasisLeadIn:
		score -= 15
	}
	return score
}

// accommodationHotelIDIsGooglePlaceID reports whether the hotel carries a
// Google hotel ID (models.IsGoogleHotelID), the only shape the Google
// price/detail RPCs can resolve into an exact-room partner matrix.
func accommodationHotelIDIsGooglePlaceID(hotel models.HotelResult) bool {
	return models.IsGoogleHotelID(hotel.HotelID)
}

// accommodationHotelIDSupportsRoomLookup keys on the ID the Google room RPC
// resolves, not on which provider won the headline.
func accommodationHotelIDSupportsRoomLookup(hotel models.HotelResult) bool {
	return accommodationHotelIDIsGooglePlaceID(hotel)
}

func accommodationBookingURLSupportsRoomLookup(rawURL string) bool {
	value := strings.ToLower(strings.TrimSpace(rawURL))
	return strings.Contains(value, "booking.com/")
}

// accommodationRoomLookupBookingURL returns the best Booking.com property URL
// to drive a room-level lookup. The user-facing hotel.BookingURL is set to the
// cheapest primary source (often Agoda/Google), which fails the booking.com/
// gate and skips Booking.com — the only source that yields exact room matches.
// When a Booking.com source exists among the hotel's other sources, recover its
// URL so the room fetch can actually run. Falls back to hotel.BookingURL
// unchanged when no Booking.com source is present, preserving behaviour for
// non-Booking hotels (defect 2, #277).
func accommodationRoomLookupBookingURL(hotel models.HotelResult) string {
	if accommodationBookingURLSupportsRoomLookup(hotel.BookingURL) {
		return hotel.BookingURL
	}
	for _, s := range hotel.Sources {
		if accommodationBookingURLSupportsRoomLookup(s.BookingURL) {
			return s.BookingURL
		}
	}
	return hotel.BookingURL
}

func accommodationSearchRoomTrustScore(room models.Room) int {
	score := 0
	if room.Price > 0 || room.NightlyPrice > 0 || room.TotalPrice > 0 {
		score += 5
	}
	if room.Currency != "" {
		score += 3
	}
	if room.ProviderURL != "" {
		score += 5
	}
	switch room.MatchConfidence {
	case models.RoomInventoryMatchExact:
		score += 40
	case models.RoomInventoryMatchSimilar:
		score += 25
	case models.RoomInventoryMatchPropertyLevelOnly:
		score -= 35
	}
	switch room.PriceConfidence {
	case models.PriceConfidenceVerified:
		score += 30
	case models.PriceConfidenceRoomLevel:
		score += 20
	case models.PriceConfidenceUnverified:
		score -= 20
	}
	switch room.PriceBasis {
	case models.PriceBasisTaxInclusiveTotal:
		score += 20
	case models.PriceBasisRoomTotal:
		score += 15
	case models.PriceBasisRoomNightly:
		score += 10
	case models.PriceBasisLeadIn:
		score -= 15
	}
	return score
}

// sortSearchOffers keeps provider ranking through verification for property
// sorts, and replaces discovery estimates with actual offer prices for price
// sorts. Currency normalization has already run on each offer.
func sortSearchOffers(offers []models.AccommodationOffer, candidates []models.HotelResult, order string, need models.AccommodationNeed) {
	sortAccommodationOffers(offers)
	if order == "" {
		return
	}
	if order != "price" && order != "expensive" {
		positions := make(map[[2]string]int, len(candidates))
		for i, hotel := range candidates {
			positions[[2]string{hotel.HotelID, hotel.Name}] = i + 1
		}
		sort.SliceStable(offers, func(i, j int) bool {
			a, b := offers[i], offers[j]
			left := positions[[2]string{a.PropertyID, a.PropertyName}]
			right := positions[[2]string{b.PropertyID, b.PropertyName}]
			return left > 0 && (right == 0 || left < right)
		})
		return
	}
	nights := float64(stayNights(need.CheckIn, need.CheckOut))
	amount := func(o models.AccommodationOffer) float64 {
		if o.TotalPrice > 0 {
			return o.TotalPrice
		}
		return o.NightlyPrice * nights
	}
	sort.SliceStable(offers, func(i, j int) bool {
		a, b := offers[i], offers[j]
		left, right := amount(a), amount(b)
		if left <= 0 || right <= 0 {
			return left > 0
		}
		ac, bc := strings.ToUpper(a.Currency), strings.ToUpper(b.Currency)
		if ac != bc {
			if ac == "" || bc == "" {
				return ac != ""
			}
			if ac == need.Currency || bc == need.Currency {
				return ac == need.Currency
			}
			return ac < bc
		}
		if order == "expensive" {
			return left > right
		}
		return left < right
	})
}

func sortAccommodationOffers(offers []models.AccommodationOffer) {
	sort.SliceStable(offers, func(i, j int) bool {
		a, b := offers[i], offers[j]
		if a.FinalTripCostReadyStatus != b.FinalTripCostReadyStatus {
			return a.FinalTripCostReadyStatus
		}
		if a.BookingReadyStatus != b.BookingReadyStatus {
			return a.BookingReadyStatus
		}
		if a.CriteriaMatched != b.CriteriaMatched {
			return a.CriteriaMatched
		}
		if accommodationConfidenceRank(a.PriceConfidence) != accommodationConfidenceRank(b.PriceConfidence) {
			return accommodationConfidenceRank(a.PriceConfidence) > accommodationConfidenceRank(b.PriceConfidence)
		}
		if accommodationBasisRank(a.PriceBasis) != accommodationBasisRank(b.PriceBasis) {
			return accommodationBasisRank(a.PriceBasis) > accommodationBasisRank(b.PriceBasis)
		}
		if !strings.EqualFold(a.Currency, b.Currency) {
			return strings.ToUpper(a.Currency) < strings.ToUpper(b.Currency)
		}
		if (a.TotalPrice > 0) != (b.TotalPrice > 0) {
			return a.TotalPrice > 0
		}
		ap, bp := accommodationComparablePrice(a), accommodationComparablePrice(b)
		if (ap > 0) != (bp > 0) {
			return ap > 0
		}
		if ap > 0 && bp > 0 && ap != bp {
			return ap < bp
		}
		return strings.ToLower(a.PropertyName+" "+a.RoomName) < strings.ToLower(b.PropertyName+" "+b.RoomName)
	})
}

func accommodationConfidenceRank(value string) int {
	switch value {
	case models.PriceConfidenceVerified:
		return 3
	case models.PriceConfidenceRoomLevel:
		return 2
	default:
		return 1
	}
}

func accommodationBasisRank(value string) int {
	switch value {
	case models.PriceBasisTaxInclusiveTotal:
		return 4
	case models.PriceBasisRoomTotal:
		return 3
	case models.PriceBasisRoomNightly:
		return 2
	default:
		return 1
	}
}

func accommodationComparablePrice(offer models.AccommodationOffer) float64 {
	if offer.TotalPrice > 0 {
		return offer.TotalPrice
	}
	return offer.NightlyPrice
}

// accommodationPriceDisplay renders an offer's price for humans, labeling the
// nightly rate and the stay total so the figure is never ambiguous. Providers
// disagree on which they quote (Agoda nightly, Google a room total), so an
// unlabeled number invited apples-to-oranges reading across offers. When both
// are present and differ it shows the nightly rate with the total in
// parentheses; when they are equal (a single night) it shows the nightly rate
// alone; when only one is known it labels that one. Returns "" with no price.
func accommodationPriceDisplay(offer models.AccommodationOffer) string {
	cur := offer.Currency
	switch {
	case offer.NightlyPrice > 0 && offer.TotalPrice > 0 && offer.NightlyPrice != offer.TotalPrice:
		return fmt.Sprintf("%s %s/night (%s %s total)", cur, summaryAmount(offer.NightlyPrice, cur), cur, summaryAmount(offer.TotalPrice, cur))
	case offer.NightlyPrice > 0:
		return fmt.Sprintf("%s %s/night", cur, summaryAmount(offer.NightlyPrice, cur))
	case offer.TotalPrice > 0:
		return fmt.Sprintf("%s %s total", cur, summaryAmount(offer.TotalPrice, cur))
	default:
		return ""
	}
}

func accommodationSearchWarnings(result *models.HotelSearchResult, offers, rejected []models.AccommodationOffer, evidence []models.AccommodationEvidence, candidateCount int) []string {
	warnings := []string{"lead_in_prices_are_candidates_only"}
	if countMatched(offers) < len(offers) {
		warnings = []string{"property_prices_require_room_verification"}
	}
	if note := result.Completeness.IncompleteNote(); note != "" {
		warnings = append(warnings, note)
	}
	if candidateCount > 0 && len(offers) == 0 {
		warnings = append(warnings, "no_criteria_matched_room_level_offers")
	}
	if len(rejected) > 0 {
		warnings = append(warnings, "some_room_level_offers_rejected_by_criteria")
	}
	if accommodationEvidenceHasWarning(evidence, models.AccommodationWarningPriceShock) {
		warnings = appendUniqueStringMCP(warnings, models.AccommodationWarningPriceShock)
	}
	return warnings
}

func reverifiedAccommodationWarnings(offers, rejected []models.AccommodationOffer, evidence []models.AccommodationEvidence, selectorSet bool) []string {
	warnings := []string{"reverified_before_booking_handoff"}
	if selectorSet && len(offers)+len(rejected) == 0 {
		warnings = append(warnings, "reverify_offer_not_found")
	}
	if len(offers) == 0 {
		warnings = append(warnings, "no_criteria_matched_room_level_offers")
	}
	if len(rejected) > 0 {
		warnings = append(warnings, "some_room_level_offers_rejected_by_criteria")
	}
	if accommodationEvidenceHasWarning(evidence, models.AccommodationWarningPriceShock) {
		warnings = appendUniqueStringMCP(warnings, models.AccommodationWarningPriceShock)
	}
	return warnings
}

func accommodationEvidenceHasWarning(evidence []models.AccommodationEvidence, want string) bool {
	for _, item := range evidence {
		for _, warning := range item.Warnings {
			if warning == want {
				return true
			}
		}
	}
	return false
}

func accommodationSearchSummary(resp accommodationSearchResponse) string {
	summary := accommodationSearchSummaryText(resp)
	if len(resp.MonthlyAlternatives) > 0 {
		summary += " See monthly_alternatives for monthly listings. Prefer cost.known_total over advertised rent. Verify incomplete charges, availability and lease terms separately."
		for _, alt := range resp.MonthlyAlternatives {
			if o := alt.MonthlyOption; o != nil {
				summary += fmt.Sprintf(" The comparison assumes a lease through %s and spreads the full rent across %d requested nights.", o.RentalCheckOut, o.RequestedNights)
				break
			}
		}
	}
	return summary + hotelUnpricedNote(resp.UnpricedOmitted) + hotelFartherNote(resp.FartherOmitted, resp.MaxDistanceKm, resp.ProviderStatuses)
}

func accommodationSearchSummaryText(resp accommodationSearchResponse) string {
	location := resp.Need.Location
	if location == "" {
		location = "requested location"
	}
	if !resp.Success || resp.TotalAvailable == 0 {
		if resp.Error != "" {
			return fmt.Sprintf("Accommodation search in %s failed: %s", location, resp.Error)
		}
		if msg, ok := incompleteAbsence("accommodation candidates in "+location, resp.ProviderStatuses); ok {
			return msg
		}
		return fmt.Sprintf("No accommodation candidates found in %s.", location)
	}
	if resp.Count == 0 && resp.CandidateCount == 0 && len(resp.MonthlyAlternatives) > 0 {
		return fmt.Sprintf("Only monthly rentals were found in %s.", location)
	}
	if resp.Count == 0 {
		return fmt.Sprintf("No criteria-matched accommodation offers found in %s after checking %d candidate properties. Discovery prices remain candidate-only; inspect rejected_offers and candidates for missing or unknown criteria.", location, resp.CandidateCount)
	}
	if resp.MatchingCount < len(resp.Offers) {
		return fmt.Sprintf("%d room matches and %d provisional property prices in %s. Verify room availability and price before booking.", resp.MatchingCount, len(resp.Offers)-resp.MatchingCount, location)
	}
	summary := fmt.Sprintf("Found %d criteria-matched accommodation offer%s in %s after checking %d candidate properties.",
		resp.Count, pluralSuffix(resp.Count), location, resp.CandidateCount)
	if resp.BookingReadyCount > 0 {
		summary += fmt.Sprintf(" %d booking-ready.", resp.BookingReadyCount)
	}
	if resp.FinalTripCostReadyCount > 0 {
		summary += fmt.Sprintf(" %d final-trip-cost-ready.", resp.FinalTripCostReadyCount)
	}
	best := resp.Offers[0]
	if disp := accommodationPriceDisplay(best); disp != "" {
		summary += fmt.Sprintf(" Best verified match: %s at %s (%s).", disp, best.PropertyName, best.RoomName)
	}
	return summary
}
