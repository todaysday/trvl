package hotels

import (
	"context"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
)

// fetchRoomAvailability is the seam used to drill into a single hotel's
// room-level inventory. Tests set it to a deterministic offline stub. It is
// declared nil (not initialized to GetRoomAvailabilityWithOpts) to avoid a
// package-level initialization cycle: the drill-down transitively references
// core search, which references this enrichment. enrichHotelRooms falls back to
// GetRoomAvailabilityWithOpts when the seam is unset.
var fetchRoomAvailability func(ctx context.Context, opts RoomSearchOptions) (*RoomAvailability, error)

// IsBookingRoomsURL reports whether the room fetch accepts u as a Booking.com
// page: an https URL on booking.com. Any other makes it refuse the lookup.
func IsBookingRoomsURL(u string) bool {
	return bookingHostAllowed(u, bookingCookieSite)
}

// BookingSourceURL returns the Booking.com hotel page from a result's booking
// source when it is an https booking.com URL; the room fetch refuses any
// other, which would fail the whole lookup. It deliberately ignores
// HotelResult.BookingURL, a display link that may be city-level and is not a
// per-hotel detail page suitable for room drill-down.
func BookingSourceURL(h models.HotelResult) string {
	for _, s := range h.Sources {
		// The search tags SearchBooking results "booking.com"; the provider
		// runtime writes its config ID, "booking".
		if (s.Provider == "booking" || s.Provider == "booking.com") && IsBookingRoomsURL(s.BookingURL) {
			return s.BookingURL
		}
	}
	return ""
}

// roomTypeToModelRoom converts an internal RoomType (the drill-down shape) into
// the models.Room carried on a HotelResult. It maps the price-trust fields so a
// tax-inclusive room is surfaced as a verified all-in rate, and a pre-tax room
// stays room-level.
func roomTypeToModelRoom(rt RoomType) models.Room {
	inclusive := rt.TaxesFeesIncluded != nil && *rt.TaxesFeesIncluded

	priceConfidence := models.PriceConfidenceRoomLevel
	priceBasis := models.PriceBasisRoomNightly
	if inclusive {
		priceConfidence = models.PriceConfidenceVerified
		priceBasis = models.PriceBasisTaxInclusiveTotal
	}

	if rt.PriceConfidence == models.PriceConfidenceUnverified {
		priceConfidence = rt.PriceConfidence
		if rt.PriceBasis != "" {
			priceBasis = rt.PriceBasis
		}
	}
	return (models.Room{
		SourceRefs: append([]models.SourceRef(nil), rt.SourceRefs...), Name: rt.Name,
		Price:      rt.Price,
		PriceScope: rt.PriceScope, PriceDerived: rt.PriceDerived,
		NightlyPrice:       rt.NightlyPrice,
		TotalPrice:         rt.TotalPrice,
		TaxesAndFees:       rt.TaxesAndFees,
		TaxesFeesIncluded:  rt.TaxesFeesIncluded,
		Currency:           rt.Currency,
		Provider:           rt.Provider,
		ProviderURL:        rt.ProviderURL,
		Source:             rt.Source,
		RateID:             rt.RateID,
		RatePlanName:       rt.RatePlanName,
		MatchConfidence:    rt.MatchConfidence,
		PriceBasis:         priceBasis,
		PriceConfidence:    priceConfidence,
		SizeM2:             rt.SizeM2,
		MaxGuests:          rt.MaxGuests,
		BedType:            rt.BedType,
		Amenities:          rt.Amenities,
		FreeCancellation:   rt.FreeCancellation != nil && *rt.FreeCancellation,
		Refundable:         rt.Refundable,
		CancellationPolicy: rt.CancellationPolicy,
		BreakfastIncluded:  rt.BreakfastIncluded != nil && *rt.BreakfastIncluded,
		Board:              rt.Board,
		Description:        rt.Description,
		InventoryOptions:   rt.InventoryOptions,
	}).Clone()
}

// hotelHasVerifiedRoom reports whether a hotel already carries a verified
// (tax-inclusive) room-level price — e.g. from Agoda's city search — so room
// enrichment never clobbers a stronger existing price.
func hotelHasVerifiedRoom(h models.HotelResult) bool {
	return len(h.RoomTypes) > 0 && h.RoomTypes[0].PriceConfidence == models.PriceConfidenceVerified
}

// enrichHotelRooms drills into the top-N ranked hotels to attach real
// room-level pricing, mirroring enrichHotelAmenities. It is opt-in
// (opts.EnrichRooms) and rate-limit aware: it skips a fetch when the room
// provider is throttled rather than provoking a persistent 429 block. Hotels
// that already carry a verified room price are left untouched.
func enrichHotelRooms(ctx context.Context, hotels []models.HotelResult, opts HotelSearchOptions) []models.HotelResult {
	return enrichHotelRoomsAt(ctx, hotels, opts, "")
}

func enrichHotelRoomsAt(ctx context.Context, hotels []models.HotelResult, opts HotelSearchOptions, location string) []models.HotelResult {
	limit := opts.EnrichRoomsLimit
	if limit <= 0 {
		limit = 5
	}
	if limit > 10 {
		limit = 10
	}

	var indices []int
	for i := range hotels {
		if (NativeHotelID(hotels[i]) != "" || GoogleRoomKey(ctx, hotels[i], opts.Rooms) != "") && !hotelHasVerifiedRoom(hotels[i]) && len(indices) < limit {
			indices = append(indices, i)
		}
	}
	if len(indices) == 0 {
		return hotels
	}

	const concurrency = 3
	type result struct {
		index   int
		rooms   []models.Room
		sources []models.PriceSource
	}

	fetch := fetchRoomAvailability
	if fetch == nil {
		fetch = GetRoomAvailabilityWithOpts
	}

	results := make(chan result, len(indices))
	sem := make(chan struct{}, concurrency)

	var wg sync.WaitGroup
	for _, idx := range indices {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			// Respect the shared rate limiter: a throttled provider stays
			// throttled, so skip rather than deepen the block.
			if HotelRateManager.IsThrottled("google") {
				return
			}
			HotelRateManager.RecordRequest("google")

			av, err := fetch(ctx, RoomSearchOptions{
				Location:        location,
				HotelID:         NativeHotelID(hotels[i]),
				GoogleEntityKey: GoogleRoomKey(ctx, hotels[i], opts.Rooms),
				CheckIn:         opts.CheckIn,
				CheckOut:        opts.CheckOut,
				Currency:        opts.Currency,
				Guests:          opts.Guests,
				ChildrenAges:    opts.ChildrenAges,
				Rooms:           opts.Rooms,
				BookingURL:      BookingSourceURL(hotels[i]),
			})
			if err != nil || av == nil || len(av.Rooms) == 0 {
				return
			}

			rooms := make([]models.Room, 0, len(av.Rooms))
			var sources []models.PriceSource
			for _, rt := range av.Rooms {
				room := roomTypeToModelRoom(rt)
				setEnrichedRoomStay(&room, av, opts)
				rooms = append(rooms, room)
				sources = append(sources, priceSourceForRoom(room))
				for _, q := range rt.InventoryOptions {
					candidate := quoteCandidate(q)
					setEnrichedRoomStay(&candidate, av, opts)
					source := priceSourceForRoom(candidate)
					if !q.CheckedAt.IsZero() {
						source.RetrievedAt = q.CheckedAt
					}
					source.Freshness = q.Freshness
					source.Warnings = append(source.Warnings, q.Warnings...)
					sources = append(sources, source)
				}
			}
			results <- result{index: i, rooms: rooms, sources: sources}
		}(idx)
	}

	go func() {
		wg.Wait()
		close(results)
	}()

	for r := range results {
		hotels[r.index].RoomTypes = models.MergeHotelRooms(hotels[r.index].RoomTypes, r.rooms)
		// Every seller's rate stays attributable. FinalizeHotelPriceTrust
		// selects the headline later; losing rates remain useful inventory.
		hotels[r.index].Sources = append(hotels[r.index].Sources, r.sources...)
	}

	return hotels
}

func setEnrichedRoomStay(room *models.Room, av *RoomAvailability, opts HotelSearchOptions) {
	room.CheckIn, room.CheckOut = av.CheckIn, av.CheckOut
	if room.CheckIn == "" {
		room.CheckIn = opts.CheckIn
	}
	if room.CheckOut == "" {
		room.CheckOut = opts.CheckOut
	}
	room.RequestedCheckIn, room.RequestedCheckOut = opts.CheckIn, opts.CheckOut
	if room.Adults == nil {
		adults := hotelAdults(opts)
		room.Adults = &adults
	}
	if room.Rooms == nil {
		count := opts.Rooms
		if count <= 0 {
			count = 1
		}
		room.Rooms = &count
	}
	if room.ChildrenAges == nil {
		room.ChildrenAges = append([]int(nil), opts.ChildrenAges...)
	}
}

// bestRoomSource builds a PriceSource from the strongest drilled room (highest
// price-confidence tier, then cheapest nightly within tier) so a verified,
// all-in room price can become the headline. Returns false when no room carries
// a usable price.
//
// Within a tier, amounts are compared in currency, the search's requested
// currency: a room in another currency is converted with conv first (#829).
// Two rooms whose amounts cannot be put in one currency are not compared at
// all: a room comparable in currency ranks ahead, and otherwise the first in
// order stays. The source keeps the room's own price and currency.
func bestRoomSource(rooms []models.Room, currency string, conv func(amount float64, from, to string) (float64, bool)) (models.PriceSource, bool) {
	want := strings.ToUpper(strings.TrimSpace(currency))
	var pick models.Room
	var pickRank headlineRank
	have := false
	for _, candidate := range rooms {
		if roomHeadlinePrice(candidate) <= 0 {
			continue
		}
		r := rankForHeadline(candidate, want, conv)
		if !have || r.outranks(pickRank) {
			pick, pickRank, have = candidate, r, true
		}
	}
	if !have {
		return models.PriceSource{}, false
	}
	return priceSourceForRoom(pick), true
}

// headlineRank is how bestRoomSource orders candidate rooms.
type headlineRank struct {
	tier   int     // price-confidence tier, higher wins
	price  float64 // nightly amount, in unit
	unit   string  // currency of price
	inWant bool    // price is in the requested currency
}

// rankForHeadline converts a room's nightly amount into the requested
// currency when conv can, so rooms quoted in different currencies compare.
func rankForHeadline(room models.Room, want string, conv func(amount float64, from, to string) (float64, bool)) headlineRank {
	nightly := roomHeadlinePrice(room)
	unit := strings.ToUpper(strings.TrimSpace(room.Currency))
	r := headlineRank{tier: priceConfidenceRank(room.PriceConfidence), price: nightly, unit: unit}
	if want == "" {
		return r
	}
	if unit == want {
		r.inWant = true
		return r
	}
	if unit == "" || conv == nil {
		return r
	}
	if v, ok := conv(nightly, unit, want); ok && v > 0 && !math.IsInf(v, 0) && !math.IsNaN(v) {
		r.price, r.unit, r.inWant = v, want, true
	}
	return r
}

// outranks reports whether r should replace other as the headline.
// Unconvertible prices are compared only when both carry the same
// named currency.
func (r headlineRank) outranks(other headlineRank) bool {
	if r.tier != other.tier {
		return r.tier > other.tier
	}
	if r.inWant != other.inWant {
		return r.inWant
	}
	return r.unit != "" && r.unit == other.unit && r.price < other.price
}

// priceSourceForRoom builds the hotel's PriceSource from the chosen room.
func priceSourceForRoom(best models.Room) models.PriceSource {
	// The fetching trvl provider is credited; the room's Provider field is
	// the seller it reported (#808).
	provider := best.Source
	if provider == "" {
		provider = "unknown"
	}
	seller := best.Provider
	if sameProvider(seller, provider) {
		seller = "" // the fetcher sold it itself ("Google Hotels" for google_hotels)
	}
	price, basis := roomHeadlinePrice(best), best.PriceBasis
	var matchesRequest *bool
	var warnings []string
	if price > 0 {
		// Native room Price/NightlyPrice is per night, even when the source
		// also supplied a verified stay total. Tax inclusion is independent.
		basis = models.PriceBasisRoomNightly
	} else if best.TotalPrice > 0 {
		price = best.TotalPrice
		basis = models.PriceBasisRoomTotal
		// Keep the original total, but a nightly headline cannot treat that
		// amount as a night's rate without a separately supplied nightly price.
		no := false
		matchesRequest = &no
		warnings = []string{"nightly_rate_not_supplied"}
	}
	source := models.PriceSource{
		Provider:     provider,
		SourceRefs:   best.SourceRefs,
		Seller:       seller,
		NightlyPrice: best.NightlyPrice, TotalPrice: best.TotalPrice,
		PriceScope: best.PriceScope, PriceDerived: best.PriceDerived,
		Price:           price,
		Currency:        best.Currency,
		BookingURL:      best.ProviderURL,
		PriceBasis:      basis,
		PriceConfidence: best.PriceConfidence,
		RetrievedAt:     time.Now(),
		RateID:          best.RateID,
		CheckIn:         best.CheckIn, CheckOut: best.CheckOut,
		RequestedCheckIn: best.RequestedCheckIn, RequestedCheckOut: best.RequestedCheckOut,
		Adults: best.Adults, ChildrenAges: best.ChildrenAges, Rooms: best.Rooms,
		TaxesFeesIncluded: best.TaxesFeesIncluded, Refundable: best.Refundable,
		CancellationPolicy: best.CancellationPolicy, Board: best.Board,
		MatchesRequest: matchesRequest, Warnings: warnings,
	}
	if best.TaxesAndFees > 0 {
		source.TaxesAndFees = &best.TaxesAndFees
	}
	return source.Clone()
}

// quoteCandidate turns one seller's inventory quote into a headline candidate.
// A merged room keeps one seller's numbers, so another seller's quote (say a
// verified Booking rate on a Google-priced room) competes on its own, credited
// to its own seller and fetcher. Price stays 0: a quote with only a stay total
// has no nightly rate to headline.
func quoteCandidate(q models.RoomInventoryQuote) models.Room {
	room := models.Room{
		Name:       q.ProviderRoomName,
		PriceScope: q.PriceScope, PriceDerived: q.PriceDerived,
		NightlyPrice:    q.NightlyPrice,
		TotalPrice:      q.TotalPrice,
		Currency:        q.Currency,
		Provider:        q.Provider,
		ProviderURL:     q.ProviderURL,
		Source:          q.Source,
		PriceBasis:      q.PriceBasis,
		PriceConfidence: q.PriceConfidence,
		RateID:          q.RateID, RatePlanName: q.ProviderRateName, MatchConfidence: q.MatchConfidence,
		TaxesAndFees: q.TaxesAndFees, TaxesFeesIncluded: q.TaxesFeesIncluded,
		Refundable: q.Refundable, CancellationPolicy: q.CancellationPolicy,
		FreeCancellation: q.FreeCancellation != nil && *q.FreeCancellation,
		Board:            q.Board, BreakfastIncluded: q.BreakfastIncluded != nil && *q.BreakfastIncluded,
		ChildrenAges: q.OccupancyChildren,
	}
	if q.OccupancyAdults > 0 {
		room.Adults = &q.OccupancyAdults
	}
	if q.Rooms > 0 {
		room.Rooms = &q.Rooms
	}
	return room.Clone()
}

// quoteCanHeadline reports whether a quote carries a nightly amount the
// headline can use: the one rule both headline selection and hasVerifiedRoom
// apply to inventory quotes.
func quoteCanHeadline(q models.RoomInventoryQuote) bool {
	return roomHeadlinePrice(quoteCandidate(q)) > 0
}

// sameProvider reports whether a seller name is the provider tag itself,
// written for display: "Google Hotels" is google_hotels, "Booking.com" is
// booking.com.
func sameProvider(seller, tag string) bool {
	return strings.EqualFold(strings.ReplaceAll(strings.TrimSpace(seller), " ", "_"), tag)
}

// roomHeadlinePrice is the per-night price a room contributes to the headline:
// the nightly rate when present, otherwise the room's single price field.
func roomHeadlinePrice(rm models.Room) float64 {
	if rm.NightlyPrice > 0 {
		return rm.NightlyPrice
	}
	return rm.Price
}
