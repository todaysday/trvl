package models

import "slices"

// Clone methods give a caller its own copy of a result shared through
// singleflight or a cache: every slice and pointer they reach is copied, and
// nil stays nil. The clone tests in internal/flights and internal/ground fill
// every field by reflection, so a reference field added later fails them until
// it is copied here.

// Clone returns a deep copy of c.
func (c *Confidence) Clone() *Confidence {
	if c == nil {
		return nil
	}
	cp := *c
	cp.Signals = slices.Clone(c.Signals)
	return &cp
}

// Clone returns a deep copy of f.
func (f FlightResult) Clone() FlightResult {
	f.SourceRefs = slices.Clone(f.SourceRefs)
	f.Warnings = slices.Clone(f.Warnings)
	f.Legs = cloneFlightLegs(f.Legs)
	f.Sources = ClonePriceSources(f.Sources)
	f.SegmentSources = ClonePriceSources(f.SegmentSources)
	if f.CarryOnIncluded != nil {
		v := *f.CarryOnIncluded
		f.CarryOnIncluded = &v
	}
	if f.CheckedBagsIncluded != nil {
		v := *f.CheckedBagsIncluded
		f.CheckedBagsIncluded = &v
	}
	f.Confidence = f.Confidence.Clone()
	return f
}

// Clone returns an independent offer, including explicitly unknown/false
// pointer values and every source's original segment and occupancy metadata.
func (s PriceSource) Clone() PriceSource {
	s.SourceRefs = slices.Clone(s.SourceRefs)
	s.MatchesRequest = cloneValue(s.MatchesRequest)
	s.CoveredRequestedNights = cloneValue(s.CoveredRequestedNights)
	s.Adults = cloneValue(s.Adults)
	s.ChildrenAges = slices.Clone(s.ChildrenAges)
	s.Rooms = cloneValue(s.Rooms)
	s.Passengers = cloneValue(s.Passengers)
	s.PassengerPrices = slices.Clone(s.PassengerPrices)
	s.TaxesAndFees = cloneValue(s.TaxesAndFees)
	s.TaxesFeesIncluded = cloneValue(s.TaxesFeesIncluded)
	s.Refundable = cloneValue(s.Refundable)
	s.CarryOnIncluded = cloneValue(s.CarryOnIncluded)
	s.CheckedBagsIncluded = cloneValue(s.CheckedBagsIncluded)
	s.SelfConnect = cloneValue(s.SelfConnect)
	s.BookDirect = cloneValue(s.BookDirect)
	s.SegmentSources = ClonePriceSources(s.SegmentSources)
	s.Warnings = slices.Clone(s.Warnings)
	s.FlightLegs = cloneFlightLegs(s.FlightLegs)
	s.GroundLegs = cloneGroundLegs(s.GroundLegs)
	s.Amenities = slices.Clone(s.Amenities)
	s.SeatsLeft = cloneValue(s.SeatsLeft)
	s.Confidence = s.Confidence.Clone()
	return s
}

// ClonePriceSources clones all offer data while preserving a nil slice.
func ClonePriceSources(sources []PriceSource) []PriceSource {
	if sources == nil {
		return nil
	}
	out := make([]PriceSource, len(sources))
	for i, source := range sources {
		out[i] = source.Clone()
	}
	return out
}

// Clone returns a caller-private room rate.
func (r Room) Clone() Room {
	r.SourceRefs = slices.Clone(r.SourceRefs)
	r.Adults = cloneValue(r.Adults)
	r.ChildrenAges = slices.Clone(r.ChildrenAges)
	r.Rooms = cloneValue(r.Rooms)
	r.TaxesFeesIncluded = cloneValue(r.TaxesFeesIncluded)
	r.Refundable = cloneValue(r.Refundable)
	r.Amenities = slices.Clone(r.Amenities)
	if r.InventoryOptions != nil {
		options := make([]RoomInventoryQuote, len(r.InventoryOptions))
		for i, option := range r.InventoryOptions {
			option.TaxesFeesIncluded = cloneValue(option.TaxesFeesIncluded)
			option.Refundable = cloneValue(option.Refundable)
			option.FreeCancellation = cloneValue(option.FreeCancellation)
			option.BreakfastIncluded = cloneValue(option.BreakfastIncluded)
			option.OccupancyChildren = slices.Clone(option.OccupancyChildren)
			option.Warnings = slices.Clone(option.Warnings)
			options[i] = option
		}
		r.InventoryOptions = options
	}
	return r
}

// Clone keeps the provider reports and every alternative quote caller-private.
func (m *HotelSearchMetadata) Clone() *HotelSearchMetadata {
	if m == nil {
		return nil
	}
	out := &HotelSearchMetadata{Alternatives: slices.Clone(m.Alternatives)}
	for i, row := range m.Alternatives {
		out.Alternatives[i] = row.Clone()
	}
	if m.Metadata != nil {
		out.Metadata = cloneHotelReport(m.Metadata).(map[string]any)
	}
	return out
}

// Provider reports are JSON scalars, string-keyed objects and arrays.
func cloneHotelReport(value any) any {
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, child := range v {
			out[key] = cloneHotelReport(child)
		}
		return out
	case []any:
		out := slices.Clone(v)
		for i, child := range v {
			out[i] = cloneHotelReport(child)
		}
		return out
	default:
		return value
	}
}

// Clone returns a caller-private hotel and every source-specific quote/fact.
func (h HotelResult) Clone() HotelResult {
	h.MonthlyOption = cloneValue(h.MonthlyOption)
	h.SourceRefs = slices.Clone(h.SourceRefs)
	if h.SourceDetails != nil {
		details := make([]HotelSourceDetails, len(h.SourceDetails))
		for i, d := range h.SourceDetails {
			d.Rating = cloneValue(d.Rating)
			d.RatingScale = cloneValue(d.RatingScale)
			d.ReviewCount = cloneValue(d.ReviewCount)
			d.ImageURLs = slices.Clone(d.ImageURLs)
			d.Amenities = slices.Clone(d.Amenities)
			d.RelaxedAmenities = slices.Clone(d.RelaxedAmenities)
			d.Details = slices.Clone(d.Details)
			details[i] = d
		}
		h.SourceDetails = details
	}
	if h.RoomTypes != nil {
		rooms := make([]Room, len(h.RoomTypes))
		for i, r := range h.RoomTypes {
			rooms[i] = r.Clone()
		}
		h.RoomTypes = rooms
	}
	h.Sources = ClonePriceSources(h.Sources)
	h.Amenities = slices.Clone(h.Amenities)
	h.UnverifiedAmenities = slices.Clone(h.UnverifiedAmenities)
	h.PriceWarnings = slices.Clone(h.PriceWarnings)
	h.Confidence = h.Confidence.Clone()
	return h
}

// Clone returns a caller-private ground connection and all its offers.
func (r GroundRoute) Clone() GroundRoute {
	r.SourceRefs = slices.Clone(r.SourceRefs)
	r.Amenities = slices.Clone(r.Amenities)
	r.Legs = cloneGroundLegs(r.Legs)
	r.Sources = ClonePriceSources(r.Sources)
	r.SeatsLeft = cloneValue(r.SeatsLeft)
	r.Confidence = r.Confidence.Clone()
	r.SeaState = cloneValue(r.SeaState)
	return r
}

func cloneGroundLegs(legs []GroundLeg) []GroundLeg {
	if legs == nil {
		return nil
	}
	out := make([]GroundLeg, len(legs))
	for i, leg := range legs {
		leg.Amenities = slices.Clone(leg.Amenities)
		out[i] = leg
	}
	return out
}

func cloneFlightLegs(legs []FlightLeg) []FlightLeg {
	if legs == nil {
		return nil
	}
	out := make([]FlightLeg, len(legs))
	for i, leg := range legs {
		leg.CheckedBagIncluded = cloneValue(leg.CheckedBagIncluded)
		leg.SeatsRemaining = cloneValue(leg.SeatsRemaining)
		out[i] = leg
	}
	return out
}

func cloneValue[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// Clone returns a deep copy of s.
func (s *HackSaving) Clone() *HackSaving {
	if s == nil {
		return nil
	}
	cp := *s
	cp.Risks = slices.Clone(s.Risks)
	cp.Steps = slices.Clone(s.Steps)
	cp.Citations = slices.Clone(s.Citations)
	if s.Candidates != nil {
		cp.Candidates = make([]FlightResult, len(s.Candidates))
		for i, f := range s.Candidates {
			cp.Candidates[i] = f.Clone()
		}
	}
	return &cp
}

// Clone returns a deep copy of d.
func (d *DestinationInfo) Clone() *DestinationInfo {
	if d == nil {
		return nil
	}
	cp := *d
	cp.Country.Languages = slices.Clone(d.Country.Languages)
	cp.Country.Currencies = slices.Clone(d.Country.Currencies)
	cp.Weather.Forecast = slices.Clone(d.Weather.Forecast)
	cp.Holidays = slices.Clone(d.Holidays)
	return &cp
}
