package hacks

// MIK-3076: nested / overlapping round-trip ticket combinator.
//
// For multi-visit scenarios where a traveller wants to be in destination
// B twice within a window (the HEL+AMS monthly commute case), the naive
// strategy is two separate round-trips:
//
//   trip 1: A1 -> B1 -> A1   (e.g. AMS -> HEL Mon..Fri week-1)
//   trip 2: A2 -> B2 -> A2   (e.g. AMS -> HEL Mon..Fri week-3)
//
// Airlines often price return-fares cheaper than one-ways, so reshuffling
// the four legs into two *overlapping* round-trips wins:
//
//   trip X: A1 -> B2 -> A1   (long stay)
//   trip Y: B1 -> A2 -> B1   (anchored at the destination)
//
// nested_live.go supplies the quotes. The ranker never substitutes a
// regular visit's return fare for a ticket on different dates.

import (
	"fmt"
	"sort"
)

// VisitWindow describes one of the two visit intents. Direction is
// always "outbound to B then back to A"; the combinator decides how to
// shuffle the legs.
type VisitWindow struct {
	// DepartDate is the desired outbound date in ISO 8601 form.
	DepartDate string
	// ReturnDate is the desired homebound date in ISO 8601 form.
	ReturnDate string
	// LegFromAToB is the priced one-way A->B leg for this window.
	LegFromAToB float64
	// LegFromBToA is the priced one-way B->A leg for this window.
	LegFromBToA float64
	// RoundTripFromA is the priced round-trip A->B->A for this window
	// (cheaper than two one-ways for many carriers — used as the
	// per-window naive baseline).
	RoundTripFromA float64
	// OuterRoundTripFromA on the first window spans both visits.
	OuterRoundTripFromA float64
	// RoundTripFromB on the second window covers the gap from the
	// first return date to the second departure date.
	RoundTripFromB float64
}

// PairingKind labels how the combinator reshuffled the four legs.
type PairingKind string

const (
	// PairingNaive is the user-facing baseline: two separate round-trips
	// rooted on side A. Always present so the savings comparison is
	// honest (zero savings vs itself).
	PairingNaive PairingKind = "naive_two_rt"
	// PairingNestedFromA reshuffles into a long A->B->A surrounding a
	// pair of independent one-ways between visits.
	PairingNestedFromA PairingKind = "nested_from_a"
	// PairingNestedFromB anchors the inner trip on side B (B->A->B)
	// while the outer trip stays on side A. This is the canonical
	// 'overlapping round-trip' pairing.
	PairingNestedFromB PairingKind = "nested_from_b"
	// PairingTwoOneWays is the explicit four-one-way bound, useful when
	// neither carrier publishes round-trip discounts and the consumer
	// wants the assignment regardless.
	PairingTwoOneWays PairingKind = "two_one_ways"
)

// PairingResult is one ranked itinerary candidate produced by the
// combinator. Cost is the total trip price in the input currency
// (caller responsible for normalisation); SavingsEUR is the absolute
// gap vs the naive baseline so callers can render "you save €X".
type PairingResult struct {
	Kind         PairingKind
	Cost         float64
	SavingsEUR   float64
	SavingsPct   float64
	Reason       string
	LegBreakdown map[string]float64
}

// EnumeratePairings constructs every pairing the combinator knows about
// from two visit windows. Pure function — it does not rank or trim;
// callers feed the result into Rank for the top-K view.
//
// A baseline requires a return fare or two one-ways for each visit.
// Missing quotes only exclude the combinations that need them.
func EnumeratePairings(w1, w2 VisitWindow) []PairingResult {
	if !visitPriced(w1) || !visitPriced(w2) || w1.ReturnDate >= w2.DepartDate {
		return nil
	}
	out := []PairingResult{naivePairing(w1, w2)}
	if w1.LegFromAToB > 0 && w1.LegFromBToA > 0 && w2.LegFromAToB > 0 && w2.LegFromBToA > 0 {
		out = append(out, twoOneWaysPairing(w1, w2))
	}
	if w1.OuterRoundTripFromA > 0 && w1.LegFromBToA > 0 && w2.LegFromAToB > 0 {
		out = append(out, nestedFromAPairing(w1, w2))
	}
	if w1.OuterRoundTripFromA > 0 && w2.RoundTripFromB > 0 {
		out = append(out, nestedFromBPairing(w1, w2))
	}
	return out
}

// Rank sorts the supplied pairings by Cost ascending and returns the
// top K (clipped to len when K is larger). Savings vs baseline are
// recomputed against the cheapest naive pairing in the input so the
// figures stay consistent if the caller pre-filtered the slice.
func Rank(pairings []PairingResult, k int) []PairingResult {
	if len(pairings) == 0 {
		return nil
	}
	sorted := make([]PairingResult, len(pairings))
	copy(sorted, pairings)
	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].Cost < sorted[j].Cost
	})

	baseline := naiveBaseline(pairings)
	for i := range sorted {
		recomputeSavings(&sorted[i], baseline)
	}

	if k <= 0 || k > len(sorted) {
		k = len(sorted)
	}
	return sorted[:k]
}

// EnumerateAndRank is the convenience wrapper most callers want: build
// all pairings from the two windows then take the top K. Returns nil
// when either window is unpriced. Top K is clipped to the candidate
// count, so passing K=99 is safe.
func EnumerateAndRank(w1, w2 VisitWindow, k int) []PairingResult {
	return Rank(EnumeratePairings(w1, w2), k)
}

func visitPriced(w VisitWindow) bool {
	return w.DepartDate != "" && w.DepartDate < w.ReturnDate && (w.RoundTripFromA > 0 || w.LegFromAToB > 0 && w.LegFromBToA > 0)
}

func independentVisitCost(w VisitWindow) float64 {
	if w.LegFromAToB <= 0 || w.LegFromBToA <= 0 {
		return w.RoundTripFromA
	}
	return preferRoundTrip(w.RoundTripFromA, w.LegFromAToB+w.LegFromBToA)
}

func naivePairing(w1, w2 VisitWindow) PairingResult {
	a, b := independentVisitCost(w1), independentVisitCost(w2)
	return PairingResult{
		Kind:   PairingNaive,
		Cost:   a + b,
		Reason: "two independent round-trips rooted on the home side; the do-nothing baseline",
		LegBreakdown: map[string]float64{
			"trip1_rt_from_a": a,
			"trip2_rt_from_a": b,
		},
	}
}

func twoOneWaysPairing(w1, w2 VisitWindow) PairingResult {
	cost := w1.LegFromAToB + w1.LegFromBToA + w2.LegFromAToB + w2.LegFromBToA
	return PairingResult{
		Kind:   PairingTwoOneWays,
		Cost:   cost,
		Reason: "four explicit one-ways; useful when the carrier does not discount round-trips",
		LegBreakdown: map[string]float64{
			"w1_a_to_b": w1.LegFromAToB,
			"w1_b_to_a": w1.LegFromBToA,
			"w2_a_to_b": w2.LegFromAToB,
			"w2_b_to_a": w2.LegFromBToA,
		},
	}
}

func nestedFromAPairing(w1, w2 VisitWindow) PairingResult {
	return PairingResult{
		Kind:   PairingNestedFromA,
		Cost:   w1.OuterRoundTripFromA + w1.LegFromBToA + w2.LegFromAToB,
		Reason: fmt.Sprintf("outer A->B->A (%s to %s) with one-ways home on %s and back on %s", w1.DepartDate, w2.ReturnDate, w1.ReturnDate, w2.DepartDate),
		LegBreakdown: map[string]float64{
			"outer_rt_from_a": w1.OuterRoundTripFromA,
			"w1_b_to_a":       w1.LegFromBToA,
			"w2_a_to_b":       w2.LegFromAToB,
		},
	}
}

func nestedFromBPairing(w1, w2 VisitWindow) PairingResult {
	return PairingResult{
		Kind:   PairingNestedFromB,
		Cost:   w1.OuterRoundTripFromA + w2.RoundTripFromB,
		Reason: fmt.Sprintf("outer A->B->A (%s to %s) wraps inner B->A->B (%s to %s)", w1.DepartDate, w2.ReturnDate, w1.ReturnDate, w2.DepartDate),
		LegBreakdown: map[string]float64{
			"outer_rt_from_a": w1.OuterRoundTripFromA,
			"inner_rt_from_b": w2.RoundTripFromB,
		},
	}
}

func preferRoundTrip(rt, twoOneWays float64) float64 {
	if rt <= 0 {
		return twoOneWays
	}
	if twoOneWays <= 0 {
		return rt
	}
	if rt < twoOneWays {
		return rt
	}
	return twoOneWays
}

func naiveBaseline(p []PairingResult) float64 {
	best := 0.0
	for _, c := range p {
		if c.Kind == PairingNaive {
			if best == 0 || c.Cost < best {
				best = c.Cost
			}
		}
	}
	return best
}

func recomputeSavings(p *PairingResult, baseline float64) {
	if baseline <= 0 {
		return
	}
	gap := baseline - p.Cost
	if gap < 0 {
		gap = 0
	}
	p.SavingsEUR = gap
	p.SavingsPct = (gap / baseline) * 100
	if gap > 0 {
		p.Reason = fmt.Sprintf("%s — saves %.2f (%.1f%%) vs naive baseline", p.Reason, gap, p.SavingsPct)
	}
}
