package models

import (
	"encoding/json"
	"slices"
	"sort"
	"strings"
	"time"
)

// MergeSourceRefs preserves every original identifier/URL and removes only
// exactly repeated provenance records. IDs and URLs are deliberately opaque.
func MergeSourceRefs(groups ...[]SourceRef) []SourceRef {
	var out []SourceRef
	seen := make(map[SourceRef]bool)
	for _, group := range groups {
		for _, ref := range group {
			if ref.ID == "" && ref.URL == "" {
				continue
			}
			if !seen[ref] {
				out = append(out, ref)
				seen[ref] = true
			}
		}
	}
	return out
}

func sourceRefDomain(ref SourceRef) string {
	if ref.Namespace != "" {
		namespace := strings.ToLower(strings.TrimSpace(ref.Namespace))
		if namespace == "airbnb_listing" {
			namespace = "airbnb"
		}
		return "namespace:" + namespace
	}
	if ref.Source != "" && ref.Source != "unknown" {
		return "source:" + strings.ToLower(strings.TrimSpace(ref.Source))
	}
	return ""
}

// sourceRefMatch distinguishes evidence for the same object from explicit
// contradictory IDs in one registry. A provider URL alone is not identity:
// search-page and checkout URLs can cover more than one physical object.
func sourceRefMatch(a, b []SourceRef) (same, conflict bool) {
	left := make(map[string]map[string]bool)
	right := make(map[string]map[string]bool)
	for i, refs := range [][]SourceRef{a, b} {
		into := left
		if i == 1 {
			into = right
		}
		for _, ref := range refs {
			switch strings.ToLower(strings.TrimSpace(ref.Kind)) {
			case "aggregate", "quote", "rate", "room":
				continue
			}
			domain := sourceRefDomain(ref)
			if domain == "" || ref.ID == "" {
				continue
			}
			if into[domain] == nil {
				into[domain] = make(map[string]bool)
			}
			into[domain][ref.ID] = true
		}
	}
	for domain, ids := range left {
		other := right[domain]
		if len(other) == 0 {
			continue
		}
		shared := false
		for id := range ids {
			shared = shared || other[id]
		}
		if shared {
			same = true
		} else {
			conflict = true
		}
	}
	return same, conflict
}

func hotelSourceRefs(h HotelResult) []SourceRef {
	refs := MergeSourceRefs(h.SourceRefs)
	for _, source := range h.Sources {
		refs = MergeSourceRefs(refs, source.SourceRefs)
		if source.BookingURL != "" {
			refs = MergeSourceRefs(refs, []SourceRef{{Source: source.Provider, URL: source.BookingURL}})
		}
	}
	// Only a single known acquisition channel can own an unqualified legacy
	// HotelID. Never assign that ID to all sellers of a previously merged row.
	provider := hotelFactProvider(h)
	hasID, hasURL := false, false
	for _, ref := range refs {
		hasID = hasID || (h.HotelID != "" && ref.ID == h.HotelID)
		hasURL = hasURL || (h.BookingURL != "" && ref.URL == h.BookingURL)
	}
	if !hasID && h.HotelID != "" {
		if len(h.SourceRefs) > 0 {
			provider = "unknown"
		}
		if provider == "" {
			provider = "unknown"
		}
		namespace := ""
		switch provider {
		case "google_hotels":
			namespace = "google_hotel_id"
		case "airbnb", "openbnb":
			namespace = "airbnb"
		}
		refs = MergeSourceRefs(refs, []SourceRef{{Source: provider, ID: h.HotelID, Namespace: namespace}})
	}
	if !hasURL && h.BookingURL != "" {
		if provider == "" {
			provider = "unknown"
		}
		refs = MergeSourceRefs(refs, []SourceRef{{Source: provider, URL: h.BookingURL}})
	}
	return refs
}

func hotelFactProvider(h HotelResult) string {
	if h.HeadlineProvider != "" {
		return h.HeadlineProvider
	}
	provider := ""
	for _, s := range h.Sources {
		if s.Provider == "" || s.Provider == "unknown" {
			continue
		}
		if provider != "" && provider != s.Provider {
			return ""
		}
		provider = s.Provider
	}
	return provider
}

func hotelSourceDetails(h HotelResult) []HotelSourceDetails {
	if len(h.SourceDetails) != 0 {
		return h.Clone().SourceDetails
	}
	provider := hotelFactProvider(h)
	if provider == "" {
		provider = "unknown"
	}
	d := HotelSourceDetails{Source: provider, Description: h.Description, Amenities: slices.Clone(h.Amenities)}
	if h.ImageURL != "" {
		d.ImageURLs = []string{h.ImageURL}
	}
	if h.Rating > 0 {
		d.Rating = cloneValue(&h.Rating)
	}
	if h.RatingScale > 0 {
		d.RatingScale = cloneValue(&h.RatingScale)
	}
	if h.ReviewCount > 0 {
		d.ReviewCount = cloneValue(&h.ReviewCount)
	}
	return []HotelSourceDetails{d}
}

func mergeHotelSourceDetails(a, b []HotelSourceDetails) []HotelSourceDetails {
	var out []HotelSourceDetails
	seen := make(map[string]bool)
	for _, list := range [][]HotelSourceDetails{a, b} {
		for _, d := range list {
			key, _ := json.Marshal(d)
			if !seen[string(key)] {
				out = append(out, d)
				seen[string(key)] = true
			}
		}
	}
	return out
}

func sortedSourceRefs(refs []SourceRef) []SourceRef {
	refs = MergeSourceRefs(refs)
	sort.Slice(refs, func(i, j int) bool {
		a, _ := json.Marshal(refs[i])
		b, _ := json.Marshal(refs[j])
		return string(a) < string(b)
	})
	return refs
}

// priceSourceIdentity includes the seller, source, opaque rate ID, dates,
// occupancy and every supplied fare condition. Retrieval age and derived
// ranking values do not make an otherwise identical quote a new offer.
func priceSourceIdentity(source PriceSource) string {
	source = source.Clone()
	source.RetrievedAt = time.Time{}
	source.Freshness = ""
	source.ComparablePrice = 0
	source.ComparableCurrency = ""
	source.MatchesRequest = nil
	source.SourceRefs = sortedSourceRefs(source.SourceRefs)
	sort.Ints(source.ChildrenAges)
	key, err := json.Marshal(source)
	if err != nil {
		return ""
	}
	return string(key)
}

func sourceMatchesRequestedStay(s PriceSource) bool {
	switch strings.ToLower(strings.TrimSpace(s.Availability)) {
	case "unknown_dates", "partial_stay", "date_mismatch":
		return false
	}
	return (s.RequestedCheckIn == "" || s.CheckIn == s.RequestedCheckIn) &&
		(s.RequestedCheckOut == "" || s.CheckOut == s.RequestedCheckOut)
}

func sourceAvailableForHeadline(s PriceSource) bool {
	if s.MatchesRequest != nil && !*s.MatchesRequest {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(s.Availability)) {
	case "unavailable", "sold_out", "sold out":
		return false
	default:
		return s.Provenance != PriceUnavailable
	}
}

// quoteComparisonKey is deliberately more conservative than physical-object
// identity. Being the same hotel/flight does not make a party-total and a
// nightly/per-person quote, or different dates and fare terms, comparable.
func quoteComparisonKey(s PriceSource) string {
	basis := s.PriceBasis
	if basis == "" {
		basis = PriceBasisLeadIn
	}
	children := slices.Clone(s.ChildrenAges)
	sort.Ints(children)
	type flightTerms struct {
		Cabin, Brand string
		CheckedBag   *bool
	}
	var legTerms []flightTerms
	for _, leg := range s.FlightLegs {
		legTerms = append(legTerms, flightTerms{leg.Cabin, leg.FareBrand, leg.CheckedBagIncluded})
	}
	key, _ := json.Marshal(struct {
		Basis, CheckIn, CheckOut, RequestedCheckIn, RequestedCheckOut string
		Adults, Rooms, Passengers                                     *int
		Children                                                      []int
		Cabin, Class, Seat, Board, CancellationPolicy                 string
		FareType                                                      FareType
		TaxesIncluded, Refundable, CarryOn, SelfConnect, BookDirect   *bool
		CheckedBags                                                   *int
		FlightTerms                                                   []flightTerms
		Provenance                                                    PriceProvenance
	}{basis, s.CheckIn, s.CheckOut, s.RequestedCheckIn, s.RequestedCheckOut,
		s.Adults, s.Rooms, s.Passengers, children, s.Cabin, s.Class, s.Seat, s.Board, s.CancellationPolicy,
		s.FareType, s.TaxesFeesIncluded, s.Refundable, s.CarryOnIncluded, s.SelfConnect, s.BookDirect,
		s.CheckedBagsIncluded, legTerms, s.Provenance})
	return string(key)
}

func comparableSources(sources []PriceSource, selected PriceSource) []PriceSource {
	key := quoteComparisonKey(selected)
	var out []PriceSource
	for _, source := range sources {
		if sourceAvailableForHeadline(source) && sourceMatchesRequestedStay(source) && quoteComparisonKey(source) == key {
			out = append(out, source)
		}
	}
	return out
}

func largestComparableGroup(sources []PriceSource, withCurrency bool) []PriceSource {
	groups := make(map[string][]PriceSource)
	for _, source := range sources {
		if source.Price <= 0 || !sourceAvailableForHeadline(source) || !sourceMatchesRequestedStay(source) {
			continue
		}
		key := quoteComparisonKey(source)
		if withCurrency {
			key = strings.ToUpper(source.Currency) + "|" + key
		}
		groups[key] = append(groups[key], source)
	}
	keys := make([]string, 0, len(groups))
	for key := range groups {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var best []PriceSource
	for _, key := range keys {
		if len(groups[key]) > len(best) {
			best = groups[key]
		}
	}
	return best
}
