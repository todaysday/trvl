package travelmcp

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

// PriceWinSellerLink identifies an opaque redirect, never a supplier property ID.
// Pass it only to PriceWin. Do not follow the redirect locally.
func PriceWinSellerLink(raw string) bool {
	return len(raw) <= 2048 && priceWinSellerLink.MatchString(raw)
}

// Unlike a discovery search, a recheck must not fall back to an earlier,
// incomplete snapshot. Read one bounded page from the original session.
func priceWinRecheck(ctx context.Context, search, poll string, args, page map[string]any) (map[string]any, error) {
	if err := sources.Require(ctx, "pricewin"); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ctx, c, close, err := connect(ctx, "pricewin")
	if err != nil {
		return nil, err
	}
	defer close()
	if poll == "poll_flight_results" {
		if t := c.Tools()[poll]; t != nil {
			page["limit"] = priceWinFlightLimit(t.InputSchema)
		}
	}
	var session string
	cached := false
	for i := 0; ; i++ {
		if i > 1 {
			if err := pausePoll(ctx); err != nil {
				return nil, err
			}
		}
		r, err := c.Call(ctx, search, args)
		if err != nil {
			return nil, err
		}
		m, err := priceWinPayload(r)
		if err != nil {
			return nil, err
		}
		if i == 0 {
			session = text(m, "sessionId")
		} else if got := text(m, "sessionId"); got != "" && got != session {
			return nil, errors.New("PriceWin returned a different search session")
		}
		// The initial acknowledgement can be the only indication of a cache hit.
		cached = cached || m["cached"] == true
		if priceWinFailed(m) {
			return nil, errors.New("PriceWin did not complete the offer recheck")
		}
		if settled(m) && m["nameLookupPending"] != true {
			if cached {
				m["cached"] = true
			}
			return m, nil
		}
		if session == "" {
			return nil, errors.New("PriceWin recheck has no session ID")
		}
		page["sessionId"] = session
		search, args = poll, page
	}
}

func recheckResult(m map[string]any, status, notice string, quotes []models.PriceSource) map[string]any {
	out := map[string]any{"notice": notice, "price_verified": false, "availability_checked": false}
	if cached, ok := m["cached"].(bool); ok {
		out["provider_cached"] = cached
		if cached && len(quotes) > 0 {
			out["notice"] = "PriceWin returned cached prices. " + notice
			if status == "matched" {
				status = "provider_cached"
			}
		}
	}
	if len(quotes) > 0 {
		for i := range quotes {
			// Neither an absent cache flag nor a cached response establishes freshness.
			if m["cached"] != false {
				quotes[i].Freshness, quotes[i].Provenance = "", ""
			}
		}
		out["seller_quotes"] = quotes
	}
	out["recheck_status"] = status
	return out
}

func matchesKnown[T comparable](want, got *T) bool {
	return want == nil || got != nil && *got == *want
}

// Keep the caller's original quote constraints even when a cheaper offer
// appears for the same property or itinerary.
func samePriceWinTerms(want, got models.PriceSource) bool {
	if !strings.EqualFold(want.Seller, got.Seller) || want.Currency != "" && want.Currency != got.Currency ||
		want.RateID != "" && want.RateID != got.RateID || want.CancellationPolicy != "" && want.CancellationPolicy != got.CancellationPolicy ||
		!matchesKnown(want.Refundable, got.Refundable) || !matchesKnown(want.TaxesFeesIncluded, got.TaxesFeesIncluded) ||
		!matchesKnown(want.CheckedBagsIncluded, got.CheckedBagsIncluded) || !matchesKnown(want.CarryOnIncluded, got.CarryOnIncluded) {
		return false
	}
	for _, r := range want.SourceRefs {
		if r.Source == "pricewin" && r.ID != "" && !slices.ContainsFunc(got.SourceRefs, func(g models.SourceRef) bool {
			return g.Source == r.Source && g.Namespace == r.Namespace && g.ID == r.ID
		}) {
			return false
		}
	}
	return true
}

func samePriceWinParty(c map[string]any, req HotelRequest) bool {
	ages, ok := c["childAges"].([]any)
	if !ok || len(ages) != len(req.ChildrenAges) || number(c["adults"]) != float64(req.Adults) || number(c["rooms"]) != float64(req.Rooms) {
		return false
	}
	for i, age := range ages {
		if n := optionalInt(age); n == nil || *n != req.ChildrenAges[i] {
			return false
		}
	}
	return true
}

// RecheckPriceWinHotel performs one named lookup for the selected sellers.
// A starting price for a hotel cannot establish room-level availability.
func RecheckPriceWinHotel(ctx context.Context, original models.HotelResult, req HotelRequest) (map[string]any, error) {
	start, err := time.Parse(time.DateOnly, req.CheckIn)
	end, endErr := time.Parse(time.DateOnly, req.CheckOut)
	if err != nil || endErr != nil || start.IsZero() || !end.After(start) {
		return nil, errors.New("invalid stay dates for PriceWin recheck")
	}
	if strings.TrimSpace(original.Name) == "" || strings.TrimSpace(req.Location) == "" || req.Adults < 1 || req.Rooms < 1 ||
		req.Infants != 0 || req.Pets != 0 || len(original.SourceRefs) == 0 {
		return nil, fmt.Errorf("%w: PriceWin requires the original property, city, sellers and supported occupancy", ErrUnsupported)
	}
	sellers := make(map[string]bool)
	for _, ref := range original.SourceRefs {
		seller := strings.ToLower(ref.Namespace)
		if ref.Source != "pricewin" || seller == "" || !PriceWinSellerLink(ref.URL) || sellers[seller] {
			return nil, fmt.Errorf("%w: PriceWin needs one original redirect per selected seller", ErrUnsupported)
		}
		sellers[seller] = true
	}
	args := map[string]any{"hotelName": original.Name, "city": req.Location, "checkIn": req.CheckIn, "checkOut": req.CheckOut,
		"adults": req.Adults, "rooms": req.Rooms, "children": len(req.ChildrenAges), "priceCurrency": req.Currency, "language": "en"}
	if len(req.ChildrenAges) > 0 {
		args["childAges"] = req.ChildrenAges
	}
	m, err := priceWinRecheck(ctx, "search_hotels_live", "poll_search_results", args,
		map[string]any{"offset": 0, "limit": priceWinPageSize, "nights": int(end.Sub(start).Hours() / 24), "hotelName": original.Name})
	if err != nil {
		return nil, err
	}
	c := object(m["comparisonContext"])
	if text(m, "checkIn") != req.CheckIn || text(m, "checkOut") != req.CheckOut || !strings.EqualFold(text(m, "city"), req.Location) {
		return recheckResult(m, "stay_mismatch", "PriceWin did not confirm the original city and dates.", nil), nil
	}
	if !samePriceWinParty(c, req) || text(c, "priceBasis") != "whole_stay_all_rooms" {
		return recheckResult(m, "party_mismatch", "PriceWin did not confirm prices for the requested stay, rooms and guests.", nil), nil
	}
	rows, err := mapPriceWinHotels(m, req)
	if err != nil {
		return nil, err
	}
	var match *models.HotelResult
	for i, row := range rows {
		if !strings.EqualFold(original.Name, row.Name) || !slices.ContainsFunc(row.SourceRefs, func(r models.SourceRef) bool {
			return PriceWinSellerLink(r.URL)
		}) {
			continue
		}
		if original.Address != "" && row.Address != "" {
			if !strings.EqualFold(original.Address, row.Address) {
				continue
			}
		} else if !slices.ContainsFunc(original.SourceRefs, func(r models.SourceRef) bool {
			return slices.ContainsFunc(row.SourceRefs, func(g models.SourceRef) bool {
				return r.Namespace == g.Namespace && r.URL != "" && r.URL == g.URL
			})
		}) {
			continue
		}
		if match != nil {
			return recheckResult(m, "ambiguous", "Several properties match the selected hotel.", nil), nil
		}
		match = &rows[i]
	}
	if match == nil {
		return recheckResult(m, "not_found", "No exact property match in the named PriceWin search.", nil), nil
	}
	var quotes []models.PriceSource
	for _, ref := range original.SourceRefs {
		for _, q := range match.Sources {
			if !strings.EqualFold(q.Seller, ref.Namespace) || !PriceWinSellerLink(q.BookingURL) {
				continue
			}
			// Without both addresses, a different redirect may point elsewhere.
			if q.BookingURL != ref.URL && (original.Address == "" || match.Address == "") {
				continue
			}
			if slices.ContainsFunc(original.Sources, func(w models.PriceSource) bool {
				return w.Provider == "pricewin" && w.BookingURL == ref.URL && !samePriceWinTerms(w, q)
			}) {
				continue
			}
			quotes = append(quotes, q)
			break
		}
	}
	status := "matched"
	if len(quotes) < len(original.SourceRefs) {
		status = "seller_missing"
	}
	out := recheckResult(m, status, "Only matching sellers' starting prices for all rooms and nights are shown. The room, rate terms and availability remain unverified.", quotes)
	out["room_rate_verified"] = false
	out["name"], out["address"] = match.Name, match.Address
	return out, nil
}
