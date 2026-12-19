package mcp

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/providers"
)

func accommodationOffersFromRooms(hotel models.HotelResult, rooms []hotels.RoomType, need models.AccommodationNeed, checkedAt time.Time) []models.AccommodationOffer {
	if len(rooms) == 0 {
		return nil
	}
	groups := groupRoomsByInventoryIdentity(rooms, need, checkedAt)
	offers := make([]models.AccommodationOffer, 0, len(groups))
	for _, group := range groups {
		// Evaluate each rate with its own terms and room evidence. Choosing the
		// cheapest first would reject a room with a matching refundable variant.
		var best models.AccommodationOffer
		var bestRank int
		merged := models.MergeRoomInventoryQuotes(group.quotes)
		completeness := inventoryCompleteness(merged)
		for i, selectedQuote := range group.quotes {
			room := group.rooms[i]
			// Fallbacks to the room or the hotel describe the room's own seller,
			// so another seller's quote never inherits them (#823).
			own := quoteFromRoomSeller(selectedQuote, room)
			basis, confidence := "", ""
			if own {
				basis, confidence = roomPriceTrust(room)
			}
			if selectedQuote.PriceBasis != "" {
				basis = selectedQuote.PriceBasis
			}
			if selectedQuote.PriceConfidence != "" {
				confidence = selectedQuote.PriceConfidence
			}
			occupancyAdults, occupancyChildren := selectedQuote.OccupancyAdults, selectedQuote.OccupancyChildren
			offer := models.AccommodationOffer{
				PropertyName: hotel.Name,
				PropertyID:   hotel.HotelID,
				OfferID:      offerIDForRoomGroup(hotel, room), Source: selectedQuote.Source, RateID: selectedQuote.RateID,
				AccommodationType: offerAccommodationType(hotel, need),
				RoomName:          canonicalRoomName(room),
				Provider:          firstNonEmpty(selectedQuote.Provider, room.Provider),
				ProviderURL:       offerProviderURL(selectedQuote, room, own),
				OccupancyAdults:   occupancyAdults,
				OccupancyChildren: occupancyChildren,
				Rooms:             selectedQuote.Rooms,
				Amenities:         append([]string(nil), room.Amenities...),
				LeadInPrice:       selectedQuote.LeadInPrice,
				NightlyPrice:      selectedQuote.NightlyPrice,
				TotalPrice:        selectedQuote.TotalPrice,
				PriceScope:        selectedQuote.PriceScope, PriceDerived: selectedQuote.PriceDerived,
				TaxesAndFees:      selectedQuote.TaxesAndFees,
				TaxesFeesIncluded: selectedQuote.TaxesFeesIncluded,
				ChargeStatus:      selectedQuote.ChargeStatus,
				Currency:          selectedQuote.Currency,
				PriceBasis:        basis,
				PriceConfidence:   confidence,
				CheckedAt:         selectedQuote.CheckedAt, ExpiresAt: selectedQuote.ExpiresAt, Warnings: append([]string(nil), selectedQuote.Warnings...),
				Freshness:             firstNonEmpty(selectedQuote.Freshness, models.ClassifyFreshness(firstNonEmpty(selectedQuote.Provider, room.Provider), checkedAt, checkedAt)),
				CancellationPolicy:    selectedQuote.CancellationPolicy,
				Refundable:            selectedQuote.Refundable,
				FreeCancellation:      selectedQuote.FreeCancellation,
				Board:                 selectedQuote.Board,
				BreakfastIncluded:     selectedQuote.BreakfastIncluded,
				InventoryCompleteness: completeness,
				InventoryOptions:      merged,
			}
			offer = normalizeOfferCurrency(offer, need.Currency)
			offer = models.EvaluateAccommodationOffer(need, offer, checkedAt)
			rank := roomInventoryQuoteRank(selectedQuote)
			if i == 0 || betterInventoryOffer(offer, best, rank, bestRank) {
				best, bestRank = offer, rank
			}
		}
		offers = append(offers, best)
	}
	return offers
}

// offerProviderURL is the selected quote's link; only the room's own seller
// falls back to the room's link. The hotel's booking link is never used: it
// can belong to another seller (#832 review).
func offerProviderURL(q models.RoomInventoryQuote, room hotels.RoomType, own bool) string {
	if !own {
		return q.ProviderURL
	}
	return firstNonEmpty(q.ProviderURL, room.ProviderURL)
}

// convertRateFunc is a package seam so tests can avoid the live FX feed.
var convertRateFunc = providers.ConvertRate

// normalizeOfferCurrency converts an offer's price fields into the requested
// currency using live FX rates (ECB via Frankfurter, with hardcoded
// fallbacks). Providers such as HousingAnywhere occasionally return a foreign
// currency (USD) even when the request asked for EUR; without this the
// criteria evaluator rejects the offer for missing_criteria:["currency"] even
// though the price is otherwise usable. Conversion only happens when a rate is
// available — if none is, the offer keeps its original currency and the
// evaluator still flags it, so we never relabel a price we could not convert.
func normalizeOfferCurrency(offer models.AccommodationOffer, want string) models.AccommodationOffer {
	want = strings.ToUpper(strings.TrimSpace(want))
	have := strings.ToUpper(strings.TrimSpace(offer.Currency))
	if want == "" || have == "" || have == want {
		return offer
	}
	rate, ok := convertRateFunc(have, want)
	if !ok {
		return offer
	}
	offer.LeadInPrice *= rate
	offer.NightlyPrice *= rate
	offer.TotalPrice *= rate
	offer.TaxesAndFees *= rate
	offer.Currency = want
	offer.Warnings = appendUniqueStringMCP(offer.Warnings, "currency_normalized")
	return offer
}

func betterInventoryOffer(candidate, best models.AccommodationOffer, rank, bestRank int) bool {
	if candidate.CriteriaMatched != best.CriteriaMatched {
		return candidate.CriteriaMatched
	}
	if rank != bestRank {
		return rank > bestRank
	}
	if candidate.Currency != best.Currency {
		return false
	}
	if candidate.TotalPrice > 0 && best.TotalPrice > 0 {
		return candidate.TotalPrice < best.TotalPrice
	}
	return candidate.NightlyPrice > 0 && best.NightlyPrice > 0 && candidate.NightlyPrice < best.NightlyPrice
}

// Keep a link to the exact room for each sighting until terms are evaluated.
type roomInventoryGroup struct {
	rooms  []hotels.RoomType
	quotes []models.RoomInventoryQuote
}

func groupRoomsByInventoryIdentity(rooms []hotels.RoomType, need models.AccommodationNeed, checkedAt time.Time) []roomInventoryGroup {
	groups := make([]roomInventoryGroup, 0, len(rooms))
	byKey := make(map[string]int, len(rooms))
	for _, room := range rooms {
		key := canonicalRoomKey(room)
		if key == "" {
			key = strings.ToLower(strings.TrimSpace(room.Provider + "|" + room.Name))
		}
		for _, q := range roomInventoryQuotes(room, need, checkedAt) {
			if roomInventoryQuotePrice(q) <= 0 || q.Currency == "" {
				continue
			}
			idx, ok := byKey[key]
			if !ok {
				idx = len(groups)
				byKey[key] = idx
				groups = append(groups, roomInventoryGroup{})
			}
			g := &groups[idx]
			g.quotes = append(g.quotes, q)
			g.rooms = append(g.rooms, room)
		}
	}
	return groups
}

func roomInventoryQuotes(room hotels.RoomType, need models.AccommodationNeed, checkedAt time.Time) []models.RoomInventoryQuote {
	if len(room.InventoryOptions) > 0 {
		out := make([]models.RoomInventoryQuote, 0, len(room.InventoryOptions))
		for _, quote := range room.InventoryOptions {
			out = append(out, completeRoomInventoryQuote(quote, room, need, checkedAt))
		}
		return out
	}
	return []models.RoomInventoryQuote{roomInventoryQuoteFromRoom(room, need, checkedAt)}
}

func roomInventoryQuoteFromRoom(room hotels.RoomType, need models.AccommodationNeed, checkedAt time.Time) models.RoomInventoryQuote {
	basis, confidence := roomPriceTrust(room)
	occupancyAdults, occupancyChildren := roomOccupancyEvidence(room, need)
	return completeRoomInventoryQuote(models.RoomInventoryQuote{
		Provider: room.Provider, Source: room.Source,
		ProviderRoomName: room.Name,
		ProviderRateName: room.RatePlanName,
		ProviderURL:      room.ProviderURL,
		RateID:           room.RateID,
		MatchConfidence:  room.MatchConfidence,
		NightlyPrice:     roomNightlyPrice(room),
		TotalPrice:       room.TotalPrice,
		PriceScope:       room.PriceScope, PriceDerived: room.PriceDerived,
		TaxesAndFees:       room.TaxesAndFees,
		TaxesFeesIncluded:  room.TaxesFeesIncluded,
		Currency:           room.Currency,
		Refundable:         room.Refundable,
		FreeCancellation:   room.FreeCancellation,
		CancellationPolicy: room.CancellationPolicy,
		Board:              room.Board,
		BreakfastIncluded:  room.BreakfastIncluded,
		OccupancyAdults:    occupancyAdults,
		OccupancyChildren:  occupancyChildren,
		Rooms:              need.Rooms,
		PriceBasis:         basis,
		PriceConfidence:    confidence,
		CheckedAt:          checkedAt,
		Freshness:          models.ClassifyFreshness(room.Provider, checkedAt, checkedAt),
	}, room, need, checkedAt)
}

// completeRoomInventoryQuote fills a quote's gaps from its room. Only a quote
// from the room's own seller borrows seller-bound fields (link, prices,
// currency, taxes, price trust, rate terms): another seller's quote keeps its
// gaps empty, since an unknown term or currency is honest and a borrowed one
// mislabels the price (#823). Stay fields (room name, match, occupancy, rooms,
// check time) fill for every quote.
func completeRoomInventoryQuote(quote models.RoomInventoryQuote, room hotels.RoomType, need models.AccommodationNeed, checkedAt time.Time) models.RoomInventoryQuote {
	own := quoteFromRoomSeller(quote, room)
	if quote.Provider == "" && (quote.Source == "" || quote.Source == room.Source) {
		quote.Provider = room.Provider
	}
	if quote.Source == "" && sellerKey(quote.Provider) == sellerKey(room.Provider) {
		quote.Source = room.Source
	}
	if quote.ProviderRoomName == "" {
		quote.ProviderRoomName = room.Name
	}
	if quote.MatchConfidence == "" {
		quote.MatchConfidence = roomMatchConfidence(room)
	}
	if own {
		quote = fillSellerFields(quote, room)
	}
	if quote.OccupancyAdults == 0 && len(quote.OccupancyChildren) == 0 {
		quote.OccupancyAdults, quote.OccupancyChildren = roomOccupancyEvidence(room, need)
	}
	if quote.Rooms == 0 {
		quote.Rooms = need.Rooms
	}
	if quote.CheckedAt.IsZero() {
		quote.CheckedAt = checkedAt
	}
	if quote.Freshness == "" && !quote.CheckedAt.IsZero() {
		quote.Freshness = models.ClassifyFreshness(quote.Provider, quote.CheckedAt, checkedAt)
	}
	quote.CompletePriceUnits(need.CheckIn, need.CheckOut)
	return quote
}

// Rate terms must never migrate between two rates from the same seller.
func quoteFromRoomSeller(q models.RoomInventoryQuote, r hotels.RoomType) bool {
	if q.PriceScope != "" && r.PriceScope != "" && q.PriceScope != r.PriceScope {
		return false
	}
	if q.Provider != "" && sellerKey(q.Provider) != sellerKey(r.Provider) {
		return false
	}
	if q.Source != "" && r.Source != "" && q.Source != r.Source {
		return false
	}
	if q.RateID != r.RateID && (q.RateID != "" || r.RateID != "") {
		return false
	}
	if q.ProviderRateName != "" && r.RatePlanName != "" && q.ProviderRateName != r.RatePlanName {
		return false
	}
	if q.ProviderURL != "" && r.ProviderURL != "" && q.ProviderURL != r.ProviderURL {
		return false
	}
	if q.Currency != "" && r.Currency != "" && !strings.EqualFold(q.Currency, r.Currency) {
		return false
	}
	if q.TaxesAndFees > 0 && r.TaxesAndFees > 0 && q.TaxesAndFees != r.TaxesAndFees {
		return false
	}
	if q.TotalPrice > 0 && r.TotalPrice > 0 && q.TotalPrice != r.TotalPrice {
		return false
	}
	if q.NightlyPrice > 0 && r.NightlyPrice > 0 && q.NightlyPrice != r.NightlyPrice {
		return false
	}
	for _, pair := range [][2]*bool{{q.Refundable, r.Refundable}, {q.FreeCancellation, r.FreeCancellation}, {q.BreakfastIncluded, r.BreakfastIncluded}, {q.TaxesFeesIncluded, r.TaxesFeesIncluded}} {
		if pair[0] != nil && pair[1] != nil && *pair[0] != *pair[1] {
			return false
		}
	}
	if q.Board != "" && r.Board != "" && q.Board != r.Board {
		return false
	}
	return q.CancellationPolicy == "" || r.CancellationPolicy == "" || q.CancellationPolicy == r.CancellationPolicy
}

// Occupancy refers to the priced party, not to a room's maximum capacity.
// Unspecified occupancy cannot contradict a parent rate.
func differentQuotedParty(a, b models.RoomInventoryQuote) bool {
	if a.Rooms > 0 && b.Rooms > 0 && a.Rooms != b.Rooms {
		return true
	}
	if a.OccupancyAdults > 0 && b.OccupancyAdults > 0 && a.OccupancyAdults != b.OccupancyAdults {
		return true
	}
	if a.OccupancyAdults == 0 && len(a.OccupancyChildren) == 0 || b.OccupancyAdults == 0 && len(b.OccupancyChildren) == 0 {
		return false
	}
	left, right := slices.Clone(a.OccupancyChildren), slices.Clone(b.OccupancyChildren)
	slices.Sort(left)
	slices.Sort(right)
	return !slices.Equal(left, right)
}

func sellerKey(s string) string {
	switch key := normalizeName(s); key {
	case "booking", "booking.com":
		return "booking.com"
	case "agoda.com":
		return "agoda"
	case "google_hotels":
		return "google hotels"
	default:
		return key
	}
}

// normalizeName lowercases a name and collapses its spacing, for seller and
// room-name matching alike.
func normalizeName(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

// fillSellerFields fills a quote's seller-bound gaps from its own seller's room.
func fillSellerFields(quote models.RoomInventoryQuote, room hotels.RoomType) models.RoomInventoryQuote {
	if quote.PriceScope == "" {
		quote.PriceScope = room.PriceScope
	}
	if quote.PriceDerived == "" && (room.PriceDerived == "nightly_price" && quote.NightlyPrice == 0 || room.PriceDerived == "total_price" && quote.TotalPrice == 0) {
		quote.PriceDerived = room.PriceDerived
	}
	if quote.Currency == "" {
		quote.Currency = room.Currency
	}
	if quote.ProviderURL == "" {
		quote.ProviderURL = room.ProviderURL
	}
	if quote.LeadInPrice == 0 && quote.NightlyPrice == 0 && (room.NightlyPrice > 0 || quote.TotalPrice == 0) {
		quote.NightlyPrice = roomNightlyPrice(room)
	}
	if quote.LeadInPrice == 0 && quote.TotalPrice == 0 {
		quote.TotalPrice = room.TotalPrice
	}
	// An unspecific advertised amount has no reliable unit.
	if quote.LeadInPrice == 0 && quote.TotalPrice == 0 && quote.NightlyPrice == 0 && room.Price > 0 &&
		roomMatchConfidence(room) == models.RoomInventoryMatchPropertyLevelOnly {
		quote.LeadInPrice = room.Price
	}
	if quote.TaxesAndFees == 0 {
		quote.TaxesAndFees = room.TaxesAndFees
	}
	if quote.TaxesFeesIncluded == nil {
		quote.TaxesFeesIncluded = room.TaxesFeesIncluded
	}
	if quote.Refundable == nil {
		quote.Refundable = room.Refundable
	}
	if quote.FreeCancellation == nil {
		quote.FreeCancellation = room.FreeCancellation
	}
	if quote.CancellationPolicy == "" {
		quote.CancellationPolicy = room.CancellationPolicy
	}
	if quote.Board == "" {
		quote.Board = room.Board
	}
	if quote.BreakfastIncluded == nil {
		quote.BreakfastIncluded = room.BreakfastIncluded
	}
	if quote.PriceBasis == "" || quote.PriceConfidence == "" {
		basis, confidence := roomPriceTrust(room)
		if quote.PriceBasis == "" {
			quote.PriceBasis = basis
		}
		if quote.PriceConfidence == "" {
			quote.PriceConfidence = confidence
		}
	}
	return quote
}

func inventoryCompleteness(quotes []models.RoomInventoryQuote) string {
	if len(quotes) == 0 {
		return models.RoomInventoryCompletenessNoProviderInventory
	}
	sellers := map[string]bool{}
	propertyLevel := 0
	exact := 0
	for _, quote := range quotes {
		if seller := sellerKey(quote.Provider); seller != "" && seller != "provider" && seller != "unknown" {
			sellers[seller] = true
		}
		switch quote.MatchConfidence {
		case models.RoomInventoryMatchPropertyLevelOnly:
			propertyLevel++
		case models.RoomInventoryMatchExact:
			exact++
		}
	}
	if propertyLevel == len(quotes) {
		return models.RoomInventoryCompletenessPropertyLevelOnly
	}
	if len(sellers) <= 1 {
		return models.RoomInventoryCompletenessSingleProvider
	}
	if exact == len(quotes) {
		return models.RoomInventoryCompletenessMultiProviderExact
	}
	return models.RoomInventoryCompletenessMultiProviderMixed
}

func canonicalRoomKey(room hotels.RoomType) string {
	name := normalizeName(room.Name)
	if name == "" {
		return ""
	}
	if room.MatchConfidence == models.RoomInventoryMatchPropertyLevelOnly {
		return "property|" + name
	}
	parts := []string{"room", name}
	if bed := normalizeName(room.BedType); bed != "" {
		parts = append(parts, "bed:"+bed)
	}
	if room.SizeM2 > 0 {
		parts = append(parts, fmt.Sprintf("sqm:%g", room.SizeM2))
	}
	if room.MaxGuests > 0 {
		parts = append(parts, fmt.Sprintf("guests:%d", room.MaxGuests))
	}
	return strings.Join(parts, "|")
}

func canonicalRoomName(room hotels.RoomType) string {
	if strings.TrimSpace(room.Name) != "" {
		return strings.TrimSpace(room.Name)
	}
	return "Accommodation option"
}

func roomMatchConfidence(room hotels.RoomType) string {
	if strings.TrimSpace(room.MatchConfidence) != "" {
		return room.MatchConfidence
	}
	return models.RoomInventoryMatchExact
}

func roomInventoryQuoteRank(quote models.RoomInventoryQuote) int {
	return roomInventoryPriceRank(quote.PriceBasis, quote.PriceConfidence, quote.MatchConfidence)
}

func roomInventoryPriceRank(basis, confidence, matchConfidence string) int {
	rank := 0
	switch matchConfidence {
	case models.RoomInventoryMatchExact:
		rank += 30
	case models.RoomInventoryMatchSimilar:
		rank += 20
	case models.RoomInventoryMatchPropertyLevelOnly:
		rank += 0
	default:
		rank += 10
	}
	switch confidence {
	case models.PriceConfidenceVerified:
		rank += 12
	case models.PriceConfidenceRoomLevel:
		rank += 8
	case models.PriceConfidenceUnverified:
		rank += 0
	}
	switch basis {
	case models.PriceBasisTaxInclusiveTotal:
		rank += 4
	case models.PriceBasisRoomTotal:
		rank += 3
	case models.PriceBasisRoomNightly:
		rank += 2
	}
	return rank
}

func roomInventoryQuotePrice(quote models.RoomInventoryQuote) float64 {
	if quote.TotalPrice > 0 {
		return quote.TotalPrice
	}
	return firstPositiveFloat(quote.NightlyPrice, quote.LeadInPrice)
}

func adultsFromGuests(guests int, childrenAges []int) int {
	if guests <= 0 {
		return 0
	}
	adults := guests - len(childrenAges)
	if adults <= 0 {
		return guests
	}
	return adults
}

func accommodationTypeFromHotelOptions(opts hotels.HotelSearchOptions) string {
	if opts.RoomType != "" {
		return accommodationTypeFromString(opts.RoomType)
	}
	if opts.PropertyType != "" {
		return accommodationTypeFromString(opts.PropertyType)
	}
	return ""
}

func accommodationTypeFromString(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "hotel", "hotel_room", "hotel room":
		return models.AccommodationTypeHotelRoom
	case "apartment", "entire_home", "entire home", "entire_apartment", "vacation_rental":
		return models.AccommodationTypeEntireApartment
	case "private", "private_room", "private room":
		return models.AccommodationTypePrivateRoom
	case "shared", "shared_room", "shared room":
		return models.AccommodationTypeSharedRoom
	case "hostel", "hostel_bed", "hostel bed":
		return models.AccommodationTypeHostelBed
	case "villa":
		return models.AccommodationTypeVilla
	default:
		// Honest default: an unrecognized or missing type string maps to ""
		// (not evidenced), never a guessed "hotel_room". Callers decide what an
		// empty type means; none of them fabricate a match from it.
		return ""
	}
}

func offerAccommodationType(hotel models.HotelResult, need models.AccommodationNeed) string {
	if evidenceType := hotelAccommodationEvidenceType(hotel); evidenceType != "" {
		return evidenceType
	}
	if need.AccommodationType != "" {
		return need.AccommodationType
	}
	// No property-type evidence and the caller stated no preference: leave the
	// type empty rather than guessing "hotel_room". An unspecified field means
	// all types are allowed, and a missing value must read as missing.
	// EvaluateAccommodationOffer reports "" honestly as a not-evidenced field
	// instead of a fabricated match.
	return ""
}

func hotelAccommodationEvidenceType(hotel models.HotelResult) string {
	if hotel.PropertyType != "" {
		return accommodationTypeFromString(hotel.PropertyType)
	}
	if inferred := accommodationTypeFromString(models.InferHotelPropertyType(hotel)); inferred != "" && inferred != "unknown" {
		return inferred
	}
	return ""
}

func roomPriceTrust(room hotels.RoomType) (string, string) {
	basis := models.PriceBasisRoomNightly
	confidence := models.PriceConfidenceRoomLevel
	if roomMatchConfidence(room) == models.RoomInventoryMatchPropertyLevelOnly {
		return firstNonEmpty(room.PriceBasis, models.PriceBasisLeadIn), models.PriceConfidenceUnverified
	}
	if room.TotalPrice > 0 && room.PriceDerived != "total_price" {
		basis = models.PriceBasisRoomTotal
		if room.TaxesFeesIncluded != nil && *room.TaxesFeesIncluded {
			basis = models.PriceBasisTaxInclusiveTotal
			confidence = models.PriceConfidenceVerified
		}
	}
	return firstNonEmpty(room.PriceBasis, basis), firstNonEmpty(room.PriceConfidence, confidence)
}

func roomNightlyPrice(room hotels.RoomType) float64 {
	if room.NightlyPrice > 0 {
		return room.NightlyPrice
	}
	// Property-level lead-in prices are NOT nightly rates — e.g. a HousingAnywhere
	// mid-term rental's room.Price is monthly rent (issue #277). Presenting it as a
	// per-night figure fabricated a ~30x inflated nightly rate. Return 0 (no nightly
	// claim) for property-level rooms; the amount stays in LeadInPrice.
	if roomMatchConfidence(room) == models.RoomInventoryMatchPropertyLevelOnly || room.TotalPrice > 0 || room.PriceBasis != "" && room.PriceBasis != models.PriceBasisRoomNightly {
		return 0
	}
	return room.Price
}

func roomOccupancyEvidence(room hotels.RoomType, need models.AccommodationNeed) (int, []int) {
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

func offerIDForRoomGroup(hotel models.HotelResult, room hotels.RoomType) string {
	id := strings.TrimSpace(hotel.HotelID)
	if id == "" && room.MatchConfidence == models.RoomInventoryMatchPropertyLevelOnly {
		for _, ref := range hotel.SourceRefs {
			if ref.ID != "" {
				id = ref.Source + ":" + ref.Namespace + ":" + ref.ID
				break
			}
		}
	}
	if id == "" {
		id = strings.TrimSpace(hotel.Name)
	}
	return strings.ToLower(strings.Join([]string{id, canonicalRoomKey(room)}, "|"))
}

func newHotelDetailError(scope, code string, err error) hotelDetailError {
	return hotelDetailError{
		Scope:   scope,
		Code:    code,
		Message: fmt.Sprintf("%s: %v", scope, err),
	}
}

func verifiedRateFromRooms(hotel models.HotelResult, rooms []hotels.RoomType, checkedAt time.Time) *hotelVerifiedRate {
	return verifiedRateFromOffers(accommodationOffersFromRooms(hotel, rooms, models.AccommodationNeed{}, checkedAt))
}

// Use the same winning rate as the published offers, including after a
// response-budget cut. Never compare a nightly amount with a stay total.
func verifiedRateFromOffers(offers []models.AccommodationOffer) *hotelVerifiedRate {
	var best *models.AccommodationOffer
	var bestRank int
	for i := range offers {
		o := &offers[i]
		if o.Currency == "" || o.PriceBasis == models.PriceBasisLeadIn || o.PriceConfidence == models.PriceConfidenceUnverified ||
			o.InventoryCompleteness == models.RoomInventoryCompletenessPropertyLevelOnly || o.TotalPrice <= 0 && o.NightlyPrice <= 0 {
			continue
		}
		rank := roomInventoryPriceRank(o.PriceBasis, o.PriceConfidence, "")
		if best == nil || betterInventoryOffer(*o, *best, rank, bestRank) {
			best, bestRank = o, rank
		}
	}
	if best == nil {
		return nil
	}
	amount := firstPositiveFloat(best.TotalPrice, best.NightlyPrice)
	if best.PriceDerived == "total_price" {
		amount = best.NightlyPrice
	}
	return &hotelVerifiedRate{
		Source: best.Source, RateID: best.RateID, Provider: best.Provider, RoomName: best.RoomName,
		Price: amount, PriceScope: best.PriceScope, PriceDerived: best.PriceDerived,
		NightlyPrice: best.NightlyPrice, TotalPrice: best.TotalPrice,
		TaxesAndFees: best.TaxesAndFees, TaxesFeesIncluded: best.TaxesFeesIncluded,
		Currency: best.Currency, BookingURL: best.ProviderURL, PriceBasis: best.PriceBasis, PriceConfidence: best.PriceConfidence,
		RetrievedAt: best.CheckedAt, Freshness: best.Freshness, CancellationPolicy: best.CancellationPolicy,
		Board: best.Board, BreakfastIncluded: best.BreakfastIncluded, Refundable: best.Refundable, FreeCancellation: best.FreeCancellation,
	}
}

func comparableRoomPrice(room hotels.RoomType) float64 {
	if room.TotalPrice > 0 {
		return room.TotalPrice
	}
	if room.NightlyPrice > 0 {
		return room.NightlyPrice
	}
	return room.Price
}
