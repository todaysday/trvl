package ground

import (
	"strings"

	"github.com/MikkoParkkola/trvl/internal/models"
)

// Select complete offers before resolving the headline. A cabin on just one
// segment cannot make a multi-segment itinerary a private cabin through fare.
func selectGroundFares(rows []models.GroundRoute, opts SearchOptions) (matched, cabins []models.GroundRoute) {
	normalize := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	want := normalize(opts.FareClass)
	matched = rows[:0]
	for _, row := range rows {
		quotes := make([]models.PriceSource, 0, len(row.Sources))
		var refs []models.SourceRef
		for _, q := range row.Sources {
			if want != "" && !strings.EqualFold(normalize(q.Class), want) {
				continue
			}
			if q.MatchesRequest != nil && !*q.MatchesRequest {
				continue
			}
			if opts.PrivateCabinForTwo && q.SeatsLeft != nil && *q.SeatsLeft < 2 {
				continue
			}
			if opts.PrivateCabinForTwo && q.Cabin != "private_for_two" {
				if row.Type == "ferry" && unverifiedTwelveGoCabin(q, opts.MaxPrice) {
					candidate := row
					candidate.Sources, candidate.SourceRefs = []models.PriceSource{q}, q.SourceRefs
					candidate.Provider, candidate.BookingURL, candidate.SeatsLeft = q.Provider, q.BookingURL, q.SeatsLeft
					cabins = append(cabins, candidate)
				}
				continue
			}
			quotes = append(quotes, q)
			refs = models.MergeSourceRefs(refs, q.SourceRefs)
		}
		if len(quotes) > 0 {
			row.Sources = quotes
			if len(refs) > 0 {
				row.SourceRefs = refs
			}
			matched = append(matched, row)
		}
	}
	// Resolve prices separately before flagging the failed privacy filter.
	// Candidate quotes must never set the best fare or savings for matches.
	cabins = models.ResolveGroundSources(cabins)
	for i := range cabins {
		cabins[i].Savings = 0
		for j := range cabins[i].Sources {
			q := &cabins[i].Sources[j]
			q.MatchesRequest = new(false)
			q.Warnings = append(q.Warnings, "12Go does not confirm exclusive occupancy for this cabin.")
		}
	}
	sortGroundRoutes(cabins)
	return matched, cabins
}

func unverifiedTwelveGoCabin(q models.PriceSource, maxPrice float64) bool {
	if q.Provider != "12go" || q.Cabin != "" || q.Price <= 0 || q.Currency == "" || q.Provenance != models.PriceLive {
		return false
	}
	name := strings.ToLower(strings.Join(strings.Fields(q.Class), " "))
	if name != "cabin for 2" && name != "cabin for two" {
		return false
	}
	// Only privacy may be uncertain when the caller also sets a budget.
	unit := q.GroundUnitSize()
	return maxPrice <= 0 || unit > 0 && q.ComparablePrice > 0 && q.ComparablePrice/float64(unit) <= maxPrice
}

// Keep only positive, source-quoted amounts in the separate section. A
// timetable with no price and a verified fare above budget do not belong here.
func partitionGroundBudget(rows []models.GroundRoute, maxPrice float64) (matched, unverified []models.GroundRoute) {
	if maxPrice <= 0 {
		return rows, nil
	}
	matched = rows[:0]
	for _, row := range rows {
		if groundWithinBudget(row, maxPrice) {
			matched = append(matched, row)
			continue
		}
		// An expensive known fare can share the same departure with an
		// unknown one. Keep only the latter, with its own references.
		var unknown []models.PriceSource
		for _, q := range row.Sources {
			if q.Price <= 0 || q.Currency == "" || q.Provenance == models.PriceUnavailable || (q.MatchesRequest != nil && !*q.MatchesRequest) {
				continue
			}
			if q.ComparablePrice <= 0 || q.GroundUnitSize() == 0 {
				unknown = append(unknown, q)
			}
		}
		if len(unknown) == 0 {
			continue
		}
		if len(unknown) != len(row.Sources) {
			row.Sources, row.SourceRefs = unknown, nil
			row.Provider, row.BookingURL = unknown[0].Provider, unknown[0].BookingURL
			row.SeatsLeft, row.Confidence, row.Amenities = nil, nil, nil
			row = models.ResolveGroundSources([]models.GroundRoute{row})[0]
		}
		unverified = append(unverified, row)
	}
	return matched, unverified
}
