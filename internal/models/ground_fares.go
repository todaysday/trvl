package models

import "strings"

// GroundFareTerms accepts only explicit carrier wording. "Cabin for 2" does
// not imply exclusive occupancy. Two spare seats do not establish the unit
// of sale. An empty unit leaves the adapter's prior contract unchanged.
func GroundFareTerms(class string) (cabin, unit string) {
	name := strings.ToLower(strings.Join(strings.Fields(class), " "))
	for _, suffix := range []string{"per cabin", "per person", "per passenger", "per group"} {
		base := strings.TrimSuffix(name, " ("+suffix+")")
		if base == name {
			base = strings.TrimSuffix(name, " "+suffix)
		}
		if base == name {
			continue
		}
		name = strings.TrimSuffix(base, " -")
		switch suffix {
		case "per cabin":
			unit = "per_cabin"
		case "per group":
			unit = "group_total"
		default:
			unit = "per_person"
		}
		break
	}
	switch name {
	case "private cabin for 2", "private cabin for two", "private 2-berth cabin", "private two-berth cabin", "private cabin for 2 persons", "cabin for 2 (private)", "cabin for 2 private":
		cabin = "private_for_two"
	}
	return cabin, unit
}

// GroundUnitSize is the divisor for the normalized per-person ground fare.
// Zero means no justified conversion. The legacy native contract quotes per
// passenger when no explicit unit is supplied.
func (s PriceSource) GroundUnitSize() int {
	switch s.PriceBasis {
	case "", "per_person", "per_passenger", "person_total":
		return 1
	case "per_cabin":
		if s.Cabin == "private_for_two" && s.Passengers != nil && *s.Passengers == 2 {
			return 2
		}
	case "group_total", "party_total":
		if s.Passengers != nil && *s.Passengers > 0 {
			return *s.Passengers
		}
	}
	return 0
}
