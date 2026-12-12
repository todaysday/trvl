package ground

import (
	"strings"

	"github.com/MikkoParkkola/trvl/internal/models"
)

// Select complete offers before resolving the headline. A cabin on just one
// segment cannot make a multi-segment itinerary a private cabin through fare.
func selectGroundFares(rows []models.GroundRoute, opts SearchOptions) []models.GroundRoute {
	normalize := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	want := normalize(opts.FareClass)
	out := rows[:0]
	for _, row := range rows {
		quotes := make([]models.PriceSource, 0, len(row.Sources))
		var refs []models.SourceRef
		for _, q := range row.Sources {
			if want != "" && !strings.EqualFold(normalize(q.Class), want) {
				continue
			}
			if opts.PrivateCabinForTwo && (q.Cabin != "private_for_two" || q.SeatsLeft != nil && *q.SeatsLeft < 2) {
				continue
			}
			if q.MatchesRequest != nil && !*q.MatchesRequest {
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
			out = append(out, row)
		}
	}
	return out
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
