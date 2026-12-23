package mcp

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
)

type splitSegment struct {
	hotel             *models.HotelResult
	Name              string             `json:"name"`
	Source            string             `json:"source"`
	Room              string             `json:"room,omitempty"`
	BookingURL        string             `json:"booking_url,omitempty"`
	SourceRefs        []models.SourceRef `json:"source_refs"`
	DetailParams      map[string]any     `json:"detail_params"`
	CheckIn           string             `json:"check_in"`
	CheckOut          string             `json:"check_out"`
	Nights            int                `json:"nights"`
	Currency          string             `json:"currency"`
	Amount            float64            `json:"quoted_total"`
	TaxesAndFees      float64            `json:"taxes_and_fees,omitempty"`
	FeesIncluded      *bool              `json:"taxes_fees_included,omitempty"`
	Confirmed         bool               `json:"full_cost_confirmed"`
	Cancellation      string             `json:"cancellation_policy,omitempty"`
	Refundable        *bool              `json:"refundable,omitempty"`
	FreeCancellation  *bool              `json:"free_cancellation,omitempty"`
	Deposit           *float64           `json:"deposit,omitempty"`
	DepositRefundable *bool              `json:"deposit_refundable,omitempty"`
	DepositEstimated  bool               `json:"deposit_estimated,omitempty"`
}

// Add explicitly excluded mandatory fees exactly once. A missing flag
// does not justify charging them again or claiming a complete stay price.
func (s splitSegment) expense() float64 {
	if s.FeesIncluded != nil && !*s.FeesIncluded && s.TaxesAndFees > 0 {
		return s.Amount + s.TaxesAndFees
	}
	return s.Amount
}

func hasSplitCoords(h *models.HotelResult) bool {
	return h != nil && h.Lat != 0 && h.Lon != 0 && h.Lat >= -90 && h.Lat <= 90 && h.Lon >= -180 && h.Lon <= 180
}

func sameSplitProperty(a, b splitSegment) bool {
	if strings.EqualFold(strings.TrimSpace(a.Name), strings.TrimSpace(b.Name)) || a.BookingURL != "" && a.BookingURL == b.BookingURL {
		return true
	}
	for _, x := range a.SourceRefs {
		for _, y := range b.SourceRefs {
			if x.ID != "" && x.ID == y.ID && (x.Source == y.Source || x.Namespace != "" && x.Namespace == y.Namespace) {
				return true
			}
		}
	}
	return a.hotel != nil && b.hotel != nil && models.HotelIdentityMatch(*a.hotel, *b.hotel) != ""
}

func newSplitSegment(h *models.HotelResult, need models.AccommodationNeed, opts hotels.HotelSearchOptions, source string, refs []models.SourceRef) splitSegment {
	params := map[string]any{"category": "hotels", "check_in": need.CheckIn, "check_out": need.CheckOut, "rooms": max(1, need.Rooms), "adults": max(1, need.Adults)}
	if len(need.ChildrenAges) > 0 {
		params["children_ages"] = need.ChildrenAges
	}
	if opts.Infants > 0 {
		params["infants"] = opts.Infants
	}
	if opts.Pets > 0 {
		params["pets"] = opts.Pets
	}
	if len(refs) == 0 {
		refs = h.SourceRefs
	}
	if len(refs) == 0 && hotels.NativeHotelID(*h) != "" {
		refs = []models.SourceRef{{Source: "google_hotels", ID: hotels.NativeHotelID(*h), Namespace: "google_hotel_id"}}
	}
	if source == "" && len(refs) > 0 {
		source = refs[0].Source
	}
	return splitSegment{hotel: h, Name: h.Name, CheckIn: need.CheckIn, CheckOut: need.CheckOut, Nights: stayNights(need.CheckIn, need.CheckOut), Currency: need.Currency, Source: source, BookingURL: h.BookingURL, DetailParams: params, SourceRefs: refs}
}

// Dated OpenBNB totals can be useful even when taxes or fees were omitted.
// Never infer a stay total from a nightly lead-in or count a discovery quote
// as a final cost. The requested search window is not a segment's stay.
func splitOpenBNB(h models.HotelResult, need models.AccommodationNeed, opts hotels.HotelSearchOptions, partial bool) []splitSegment {
	var out []splitSegment
	if len(h.UnverifiedAmenities) > 0 || need.MinStars > h.Stars || !simpleSplitNeed(need) ||
		need.AccommodationType != "" && hotelAccommodationEvidenceType(h) != need.AccommodationType {
		return nil
	}
	for _, d := range h.SourceDetails {
		if d.Source == "openbnb" && len(d.RelaxedAmenities) > 0 {
			return nil
		}
	}
	for _, q := range h.Sources {
		if q.Provider != "openbnb" || q.TotalPrice <= 0 || q.PriceDerived == "total_price" || q.PriceScope != "entire_party" ||
			q.PriceBasis != models.PriceBasisRoomTotal && q.PriceBasis != models.PriceBasisTaxInclusiveTotal ||
			q.MatchesRequest != nil && !*q.MatchesRequest || q.Freshness == models.FreshnessStale ||
			q.Adults == nil || *q.Adults != max(1, need.Adults) || q.Rooms == nil || *q.Rooms != max(1, need.Rooms) ||
			!slices.Equal(q.ChildrenAges, need.ChildrenAges) || q.Pets != opts.Pets || q.Infants != opts.Infants || !strings.EqualFold(q.Currency, need.Currency) {
			continue
		}
		if partial {
			if q.Availability != "partial_stay" && q.Availability != "alternative_dates" && q.Availability != "suggested_dates" {
				continue
			}
			if q.CheckIn < need.CheckIn || q.CheckOut > need.CheckOut || q.CheckIn >= q.CheckOut || q.CheckIn != need.CheckIn && q.CheckOut != need.CheckOut {
				continue
			}
			if q.RequestedCheckIn != "" && q.RequestedCheckIn != need.CheckIn || q.RequestedCheckOut != "" && q.RequestedCheckOut != need.CheckOut {
				continue
			}
			if q.CoveredRequestedNights != nil && *q.CoveredRequestedNights != stayNights(q.CheckIn, q.CheckOut) {
				continue
			}
		} else if q.CheckIn != need.CheckIn || q.CheckOut != need.CheckOut || q.Availability != "exact_dates" && q.Availability != "available" {
			continue
		}
		side := need
		side.CheckIn, side.CheckOut = q.CheckIn, q.CheckOut
		s := newSplitSegment(&h, side, opts, q.Provider, q.SourceRefs)
		if len(s.SourceRefs) == 0 {
			continue
		}
		s.BookingURL = firstNonEmpty(q.BookingURL, h.BookingURL)
		s.Amount, s.FeesIncluded = q.TotalPrice, q.TaxesFeesIncluded
		if q.TaxesAndFees != nil {
			s.TaxesAndFees = *q.TaxesAndFees
		}
		s.Cancellation, s.Refundable = q.CancellationPolicy, q.Refundable
		s.Confirmed = q.Availability == "available" && q.PriceConfidence == models.PriceConfidenceRoomLevel &&
			q.TaxesFeesIncluded != nil && *q.TaxesFeesIncluded && q.ChargeStatus.AllIncluded()
		out = append(out, s)
	}
	return out
}

// A listing-only rate does not prove hard requirements about the room.
func simpleSplitNeed(n models.AccommodationNeed) bool {
	return n.MinBedrooms == 0 && n.MinBeds == 0 && n.MinBathrooms == 0 && len(n.RequiredAmenities) == 0 && !n.MustHaveKitchen && !n.MustHaveWifi && !n.MustHaveWorkspace && !n.BreakfastRequired && !n.RefundableRequired && !n.FreeCancellationRequired
}

func validSplitOffer(q models.AccommodationOffer, need models.AccommodationNeed, opts hotels.HotelSearchOptions) bool {
	if !q.BookingReady() || q.TotalPrice <= 0 || q.PriceDerived == "total_price" || !strings.EqualFold(q.Currency, need.Currency) || q.PriceBasis == models.PriceBasisLeadIn ||
		slices.Contains(q.Warnings, "currency_normalized") || q.Freshness == models.FreshnessStale || !q.ExpiresAt.IsZero() && q.ExpiresAt.Before(time.Now()) || opts.Pets > 0 || opts.Infants > 0 {
		return false
	}
	switch q.PriceScope {
	case "entire_party":
		return true
	case "", "per_room":
		return need.Rooms <= 1
	case "per_person":
		return need.Adults == 1 && len(need.ChildrenAges) == 0
	}
	return false
}

func splitLeaseAllowed(need models.AccommodationNeed, alt monthlyAlternative) bool {
	c := alt.Cost
	return simpleSplitNeed(need) && need.AccommodationType == "" && need.MinStars == 0 && len(alt.UnverifiedAmenities) == 0 && c != nil && c.Tier == "confirmed" && c.KnownTotal > 0 && c.Currency == need.Currency && c.RentalCheckOut == need.CheckOut && c.RequestedCheckOut == need.CheckOut && c.PaidNights == stayNights(need.CheckIn, need.CheckOut)
}

func splitBaseline(offers []models.AccommodationOffer, monthly []monthlyAlternative, need models.AccommodationNeed, opts hotels.HotelSearchOptions) float64 {
	var best float64
	for _, q := range offers {
		if validSplitOffer(q, need, opts) && q.FinalTripCostReady() && q.TaxesFeesIncluded != nil && *q.TaxesFeesIncluded && (best == 0 || q.TotalPrice < best) {
			best = q.TotalPrice
		}
	}
	for _, alt := range monthly {
		if splitLeaseAllowed(need, alt) && (best == 0 || alt.Cost.KnownTotal < best) {
			best = alt.Cost.KnownTotal
		}
	}
	return best
}

func searchSplitSegment(ctx context.Context, req hotelSearchRequest, need models.AccommodationNeed, monthlyLimit int) ([]splitSegment, bool) {
	// A separate capture prevents another date's cursor, alternatives or
	// metadata replacing the main search. Scope and caller deadlines survive.
	ctx = context.WithValue(ctx, captureKey{}, &searchCapture{})
	need.CheckIn, need.CheckOut = req.CheckIn, req.CheckOut
	opts := &req.Options
	opts.CheckIn, opts.CheckOut = req.CheckIn, req.CheckOut
	opts.Cursor, opts.DiscoverPartialStays, opts.DateFlexibilityDays = "", false, 0
	opts.MinPartialNights, opts.MaxPartialSearches, opts.TargetResults = 0, 0, 0
	opts.MaxPages, opts.EnrichRoomsLimit = 1, 2
	if hotels.MonthlyComparisonCheckOut(need.CheckIn, need.CheckOut) != "" || monthlyLimit == 0 {
		opts.StayTerm = hotels.StayNightly
	}
	result, err := runHotelSearch(ctx, req)
	if err != nil || result == nil {
		return nil, true
	}
	incomplete := result.Error != "" || len(result.ProviderStatuses) > 0 && !result.Completeness.MayClaimExhaustive()
	monthlyNeed := need
	// A monthly advertisement alone cannot decide a multi-month budget.
	monthlyNeed.MaxTotalPrice = 0
	rows, monthly, _ := separateMonthlyAlternatives(result.Hotels, monthlyNeed, need.Currency, 2)
	var out []splitSegment
	if monthlyLimit > 0 && len(monthly) > 0 && opts.Rooms <= 1 && hotels.MonthlyStayEligible(need.CheckIn, need.CheckOut) && hotels.MonthlyComparisonCheckOut(need.CheckIn, need.CheckOut) == "" {
		startMonthlyChecks(ctx, monthly, need, *opts, min(2, monthlyLimit))()
		for _, a := range monthly {
			if !splitLeaseAllowed(need, a) || len(a.SourceRefs) == 0 {
				continue
			}
			h := &models.HotelResult{Name: a.Name, BookingURL: a.BookingURL, SourceRefs: a.SourceRefs}
			for i := range result.Hotels {
				if slices.Equal(result.Hotels[i].SourceRefs, a.SourceRefs) {
					h = &result.Hotels[i]
					break
				}
			}
			s := newSplitSegment(h, need, *opts, a.HeadlineProvider, a.SourceRefs)
			s.Amount, s.Confirmed, s.FeesIncluded, s.Deposit = a.Cost.KnownTotal, true, mcpBoolPtr(true), a.Cost.Deposit
			s.DepositEstimated, s.DepositRefundable = a.Cost.DepositEstimated, a.Cost.DepositRefundable
			out = append(out, s)
		}
	}
	for i := range rows {
		h := &rows[i]
		if need.MinStars > h.Stars || len(h.UnverifiedAmenities) > 0 {
			continue
		}
		out = append(out, splitOpenBNB(*h, need, *opts, false)...)
		if len(h.RoomTypes) == 0 {
			continue
		}
		now := time.Now()
		rooms := roomTypesFromHotelSearchInventory(*h, need, now)
		for _, q := range accommodationOffersFromRooms(*h, rooms, need, now) {
			if why := stayOfferBudget(ctx, q, *opts); why != "" {
				continue
			}
			if !validSplitOffer(q, need, *opts) {
				continue
			}
			s := newSplitSegment(h, need, *opts, firstNonEmpty(q.Source, h.HeadlineProvider), nil)
			if len(s.SourceRefs) == 0 {
				continue
			}
			s.BookingURL, s.Room = firstNonEmpty(q.ProviderURL, h.BookingURL), q.RoomName
			s.Amount, s.FeesIncluded, s.TaxesAndFees = q.TotalPrice, q.TaxesFeesIncluded, q.TaxesAndFees
			s.Cancellation, s.Refundable, s.FreeCancellation = q.CancellationPolicy, q.Refundable, q.FreeCancellation
			s.Confirmed = q.FinalTripCostReady() && q.TaxesFeesIncluded != nil && *q.TaxesFeesIncluded
			out = append(out, s)
		}
	}
	return out, incomplete
}
