package mcp

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
	"github.com/MikkoParkkola/trvl/internal/travelmcp"
)

var compareNamedStay = hotels.SearchHotelsByNameForStay

// A room-level result often omits location. Resolve it within the original
// search only. Never assign one of several same-name apartments by guesswork.
func (c *searchCapture) snapshotWithProperty(row map[string]any) map[string]any {
	snap := searchSnapshot(row)
	if c.category != sources.Hotels {
		return snap
	}
	snap["location"] = c.location
	id := firstNonEmpty(argString(row, "property_id"), argString(row, "hotel_id"))
	name := firstNonEmpty(argString(row, "property_name"), argString(row, "name"))
	if id == "" || name == "" {
		return snap
	}
	var match *models.HotelResult
	for i := range c.hotels {
		h := &c.hotels[i]
		if h.HotelID != id || h.Name != name {
			continue
		}
		if match != nil {
			return snap
		}
		match = h
	}
	if match != nil {
		snap["lat"], snap["lon"] = match.Lat, match.Lon
		snap["address"], snap["property_type"] = match.Address, match.PropertyType
	}
	return snap
}

type providerComparison struct {
	Status     string             `json:"status"`
	Match      string             `json:"matched_by,omitempty"`
	Name       string             `json:"name"`
	SourceRefs []models.SourceRef `json:"source_refs,omitempty"`
	Coverage   map[string]string  `json:"coverage,omitempty"`
	Rates      []comparisonRate   `json:"rates,omitempty"`
	Truncated  bool               `json:"truncated,omitempty"`
	Notice     string             `json:"notice"`
}
type comparisonRate struct {
	models.RoomInventoryQuote
	Group  int    `json:"equivalent_terms_group,omitempty"`
	Origin string `json:"origin"`
}

func compareProperty(ctx context.Context, args, body, p map[string]any, refs []models.SourceRef) (*providerComparison, error) {
	snap, _ := body["search_snapshot"].(map[string]any)
	if snap == nil {
		snap, _ = args["comparison_property"].(map[string]any)
	}
	anchor := models.HotelResult{
		Name:    strings.TrimSpace(firstNonEmpty(argString(snap, "property_name"), argString(snap, "name"))),
		Address: argString(snap, "address"), Lat: argFloat(snap, "lat", 0), Lon: argFloat(snap, "lon", 0),
		PropertyType: argString(snap, "property_type"), SourceRefs: refs,
	}
	location := strings.TrimSpace(argString(snap, "location"))
	if (anchor.Lat == 0) != (anchor.Lon == 0) {
		anchor.Lat, anchor.Lon = 0, 0
	}
	if anchor.Name == "" || len(anchor.Name) > 512 || len(location) > 512 || len(anchor.Address) > 1024 || math.Abs(anchor.Lat) > 90 || math.Abs(anchor.Lon) > 180 {
		return nil, fmt.Errorf("compare_providers requires a named hotel card or comparison_property with the original name, city and available address or coordinates")
	}
	result := &providerComparison{Status: "no_identity_match", Name: anchor.Name, Coverage: map[string]string{},
		Notice: "One page per channel. Only rates with the same equivalent_terms_group share explicit room, party, board, cancellation and tax terms. Check availability before booking."}
	opts := hotels.HotelSearchOptions{CheckIn: argString(p, "check_in"), CheckOut: argString(p, "check_out"), Currency: sources.RequestUSD, Rooms: argInt(p, "rooms", 1), ChildrenAges: argIntSlice(p, "children_ages"), Infants: argInt(p, "infants", 0), Pets: argInt(p, "pets", 0), MaxPages: 1}
	opts.Guests = argInt(p, "adults", 2) + len(opts.ChildrenAges)
	opts.Sources = sources.From(ctx)
	if len(opts.Sources) == 0 {
		opts.Sources = []string{"google_hotels", "agoda", "booking", "trivago", "expedia"}
		for _, channel := range []string{"hotelscombined", "pricewin", "openbnb"} {
			if travelmcp.Enabled(channel) {
				opts.Sources = append(opts.Sources, channel)
			}
		}
	}
	// An original HC link fixes the property, the party and any offer
	// filters. A second city-wide search would drop e.g. seller exclusions.
	// The direct detail read below can refresh the exact same scoped offers.
	for _, ref := range refs {
		if ref.Source != "hotelscombined" || !sources.Selected(ctx, ref.Source) || !hotelDetailSupported(ref) {
			continue
		}
		opts.Sources = slices.DeleteFunc(opts.Sources, func(name string) bool { return name == ref.Source })
		if len(opts.Sources) == 0 {
			result.Status, result.Match = "matched", "property_id"
			return result, nil
		}
		var err error
		ctx, err = sources.With(ctx, opts.Sources)
		if err != nil {
			return nil, err
		}
		break
	}
	child, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	matches, statuses, err := compareNamedStay(child, anchor.Name, location, opts)
	for _, s := range statuses {
		result.Coverage[s.ID] = s.Status
	}
	if err != nil && !errors.Is(err, hotels.ErrNoNameMatch) && len(matches) == 0 {
		result.Status = "search_unavailable"
		return result, nil
	}
	var selected *models.HotelResult
	for i := range matches {
		h := &matches[i]
		why := models.HotelIdentityMatch(anchor, *h)
		if why == "" {
			continue
		}
		if selected != nil {
			result.Match = ""
			result.Status = "ambiguous"
			return result, nil
		}
		result.Match = why
		selected = h
	}
	if selected == nil {
		return result, nil
	}
	result.Status = "matched"
	for _, r := range selected.SourceRefs {
		if !sources.Selected(ctx, r.Source) || r.Source == "unknown" {
			continue
		}
		if len(result.SourceRefs) >= 16 || encodedSize(result.SourceRefs)+encodedSize(r) > 4800 {
			result.Truncated = true
			continue
		}
		result.SourceRefs = append(result.SourceRefs, r)
	}
	// Newly discovered references cannot mask or invalidate the original.
	if _, conflict := detailTargets(models.MergeSourceRefs(refs, result.SourceRefs)); conflict {
		result.Status = "ambiguous"
		result.Match = ""
		result.SourceRefs = nil
		return result, nil
	}
	party := comparisonParty(p)
	for _, room := range selected.RoomTypes {
		if room.CheckIn != "" && room.CheckIn != opts.CheckIn || room.CheckOut != "" && room.CheckOut != opts.CheckOut {
			continue
		}
		q := models.RoomInventoryQuote{Source: room.Source, Provider: room.Provider, ProviderURL: room.ProviderURL, ProviderRoomName: room.Name, ProviderRateName: room.RatePlanName, RateID: room.RateID, MatchConfidence: room.MatchConfidence,
			Currency: room.Currency, NightlyPrice: room.NightlyPrice, TotalPrice: room.TotalPrice, PriceBasis: room.PriceBasis, PriceScope: room.PriceScope, PriceConfidence: room.PriceConfidence, PriceDerived: room.PriceDerived,
			TaxesAndFees: room.TaxesAndFees, TaxesFeesIncluded: room.TaxesFeesIncluded, OccupancyChildren: room.ChildrenAges, Refundable: room.Refundable, CancellationPolicy: room.CancellationPolicy, Board: room.Board}
		if room.Adults != nil {
			q.OccupancyAdults = *room.Adults
		}
		if room.Rooms != nil {
			q.Rooms = *room.Rooms
		}
		if room.BreakfastIncluded {
			v := true
			q.BreakfastIncluded = &v
		}
		if room.FreeCancellation {
			v := true
			q.FreeCancellation = &v
		}
		if q.NightlyPrice == 0 && q.TotalPrice == 0 {
			q.LeadInPrice = room.Price
		}
		if !differentQuotedParty(q, party) {
			result.addRate(ctx, q, "room")
		}
		for _, item := range room.InventoryOptions {
			if !differentQuotedParty(item, party) {
				result.addRate(ctx, item, "room")
			}
		}
	}
	result.addSearchRates(ctx, selected.Sources, p, "discovery")
	return result, nil
}

func (c *providerComparison) addSearchRates(ctx context.Context, offers []models.PriceSource, p map[string]any, origin string) {
	in, out := argString(p, "check_in"), argString(p, "check_out")
	party := comparisonParty(p)
	for _, q := range offers {
		if q.CheckIn != "" && q.CheckIn != in || q.CheckOut != "" && q.CheckOut != out || q.MatchesRequest != nil && !*q.MatchesRequest {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(q.Availability)) {
		case "partial_stay", "unknown_dates", "date_mismatch":
			continue
		}
		r := models.RoomInventoryQuote{Source: q.Provider, Provider: firstNonEmpty(q.Seller, q.Provider), ProviderURL: q.BookingURL, RateID: q.RateID, Currency: q.Currency, PriceBasis: q.PriceBasis, PriceScope: q.PriceScope, PriceConfidence: q.PriceConfidence, PriceDerived: q.PriceDerived,
			NightlyPrice: q.NightlyPrice, TotalPrice: q.TotalPrice, TaxesFeesIncluded: q.TaxesFeesIncluded, Refundable: q.Refundable, Board: q.Board, CancellationPolicy: q.CancellationPolicy, Warnings: q.Warnings, CheckedAt: q.RetrievedAt, Freshness: q.Freshness, OccupancyChildren: q.ChildrenAges}
		if q.Adults != nil {
			r.OccupancyAdults = *q.Adults
		}
		if q.Rooms != nil {
			r.Rooms = *q.Rooms
		}
		if q.TaxesAndFees != nil {
			r.TaxesAndFees = *q.TaxesAndFees
		}
		if r.TotalPrice == 0 && r.NightlyPrice == 0 {
			r.LeadInPrice = q.Price
		}
		if !differentQuotedParty(r, party) {
			c.addRate(ctx, r, origin)
		}
	}
}

func comparisonParty(p map[string]any) models.RoomInventoryQuote {
	return models.RoomInventoryQuote{Rooms: argInt(p, "rooms", 1), OccupancyAdults: argInt(p, "adults", 2), OccupancyChildren: argIntSlice(p, "children_ages")}
}

func (c *providerComparison) addRate(ctx context.Context, q models.RoomInventoryQuote, origin string) {
	if q.Source == "" || !sources.Selected(ctx, q.Source) || q.Currency == "" || q.LeadInPrice <= 0 && q.TotalPrice <= 0 && q.NightlyPrice <= 0 {
		return
	}
	r := comparisonRate{RoomInventoryQuote: q, Origin: origin}
	if len(c.Rates) >= 20 || encodedSize(c.Rates)+encodedSize(r) > 9800 {
		c.Truncated = true
		return
	}
	c.Rates = append(c.Rates, r)
}

// Direct Google partner prices and Booking room quotes have different
// occupancy evidence. Retain their links even when no equivalent pair exists.
func (c *providerComparison) addDirectRates(ctx context.Context, rows []map[string]any, p map[string]any) {
	party := comparisonParty(p)
	for _, row := range rows {
		d, _ := row["details"].(map[string]any)
		ref, _ := row["source_ref"].(models.SourceRef)
		if ref.Source == "hotelscombined" {
			status := argString(d, "search_offers_status")
			if c.Coverage != nil {
				c.Coverage[ref.Source] = firstNonEmpty(status, argString(row, "status"))
			}
			// An empty refresh supersedes earlier discovery prices. Stale
			// fallbacks remain visible only in the labeled details envelope.
			if status == "observed" || status == "cached" || status == "property_not_found" ||
				status == "no_matching_offers" || status == "stale_if_error" {
				c.Rates = slices.DeleteFunc(c.Rates, func(r comparisonRate) bool { return r.Source == ref.Source })
			}
			if status == "observed" || status == "cached" {
				offers, _ := d["search_offers"].([]models.PriceSource)
				c.addSearchRates(ctx, offers, p, status)
			}
			continue
		}
		rates, _ := d["prices"].([]models.ProviderPrice)
		rooms, _ := d["rooms"].([]hotels.RoomType)
		if ref.Source == "google_hotels" && ref.Namespace == googleEntityNS {
			rooms = hotels.GoogleEntityRooms(d)
			rates = nil
		}
		for _, r := range rates {
			q := models.RoomInventoryQuote{Source: ref.Source, Provider: r.Provider, ProviderURL: r.ProviderURL, FreeCancellation: r.FreeCancellation, CancellationPolicy: r.FreeCancellationUntil, PriceBasis: r.PriceBasis, PriceConfidence: r.PriceConfidence, Currency: r.Currency, NightlyPrice: r.NightlyPrice, TotalPrice: r.TotalPrice}
			if r.TotalPrice == 0 && r.NightlyPrice == 0 {
				q.LeadInPrice = r.Price
			}
			c.addRate(ctx, q, "direct")
		}
		for _, r := range rooms {
			q := models.RoomInventoryQuote{Source: ref.Source, Provider: r.Provider, ProviderURL: r.ProviderURL, ProviderRoomName: r.Name, ProviderRateName: r.RatePlanName, RateID: r.RateID, MatchConfidence: r.MatchConfidence, PriceDerived: r.PriceDerived,
				PriceScope: r.PriceScope, PriceBasis: r.PriceBasis, PriceConfidence: r.PriceConfidence, Currency: r.Currency, NightlyPrice: r.NightlyPrice, TotalPrice: r.TotalPrice, TaxesFeesIncluded: r.TaxesFeesIncluded, TaxesAndFees: r.TaxesAndFees, Refundable: r.Refundable, FreeCancellation: r.FreeCancellation, CancellationPolicy: r.CancellationPolicy, Board: r.Board, BreakfastIncluded: r.BreakfastIncluded}
			if r.TotalPrice == 0 && r.NightlyPrice == 0 {
				q.LeadInPrice = r.Price
			}
			c.addRate(ctx, q, "direct")
			for _, item := range r.InventoryOptions {
				if item.Source == "" {
					item.Source = ref.Source
				}
				if !differentQuotedParty(item, party) {
					c.addRate(ctx, item, "direct")
				}
			}
		}
	}
	c.groupRates(p)
}

// Require affirmative evidence for each comparable field. In particular,
// missing breakfast/cancellation flags cannot make two unknowns equivalent.
func (c *providerComparison) groupRates(p map[string]any) {
	if argInt(p, "infants", 0) > 0 || argInt(p, "pets", 0) > 0 {
		return
	}
	type terms struct {
		room, plan, currency, board, policy, scope, basis string
		free, refundable, breakfast                       bool
	}
	party := comparisonParty(p)
	first := map[terms]int{}
	group := 0
	for i := range c.Rates {
		r := &c.Rates[i]
		if r.MatchConfidence != "" && r.MatchConfidence != models.RoomInventoryMatchExact ||
			normalizeName(r.ProviderRoomName) == "" || sellerKey(r.Provider) == "" || r.TotalPrice <= 0 || r.TaxesFeesIncluded == nil || !*r.TaxesFeesIncluded ||
			r.Refundable == nil || r.FreeCancellation == nil || strings.TrimSpace(r.CancellationPolicy) == "" ||
			r.BreakfastIncluded == nil || strings.TrimSpace(r.Board) == "" ||
			r.OccupancyAdults == 0 || r.Rooms == 0 || differentQuotedParty(r.RoomInventoryQuote, party) || r.PriceScope != "entire_party" && !(r.PriceScope == "per_room" && r.Rooms == 1) ||
			r.PriceBasis != models.PriceBasisRoomTotal && r.PriceBasis != models.PriceBasisTaxInclusiveTotal && r.PriceBasis != models.PriceBasisRoomNightly ||
			r.PriceConfidence != models.PriceConfidenceVerified || r.Freshness == "stale" || !r.ExpiresAt.IsZero() && time.Now().After(r.ExpiresAt) {
			continue
		}
		key := terms{room: normalizeName(r.ProviderRoomName), plan: r.ProviderRateName, currency: r.Currency, board: r.Board,
			policy: r.CancellationPolicy, scope: r.PriceScope, basis: r.PriceBasis, refundable: *r.Refundable,
			free: *r.FreeCancellation, breakfast: *r.BreakfastIncluded}
		j, ok := first[key]
		if !ok {
			first[key] = i
			continue
		}
		base := &c.Rates[j]
		if base.Group == 0 {
			if sellerKey(r.Provider) == sellerKey(base.Provider) {
				continue
			}
			group++
			base.Group = group
		}
		r.Group = base.Group
	}
}
