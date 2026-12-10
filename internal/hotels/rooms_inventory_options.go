package hotels

import (
	"slices"
	"strconv"
	"strings"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func appendRoomInventoryOption(options []models.RoomInventoryQuote, quote models.RoomInventoryQuote) []models.RoomInventoryQuote {
	if quote.Provider == "" && quote.ProviderRoomName == "" && quote.NightlyPrice == 0 && quote.TotalPrice == 0 {
		return options
	}
	at, ok := sameRateIndex(options, quote)
	if !ok {
		return append(options, quote)
	}
	kept, changed := combineSameRate(options[at], quote)
	if !changed {
		return options
	}
	// options may be shared with a caller's room: change a copy.
	out := append([]models.RoomInventoryQuote(nil), options...)
	out[at] = kept
	return out
}

// sameRateIndex finds the one listed option that is the same rate as quote.
// Among options with the same display fields and compatible terms, an exact
// rate-ID match wins outright. A quote that fits several options and
// cannot say which stays separate rather than pinned to the wrong one (#890
// review), so that case, like no match, reports false.
func sameRateIndex(options []models.RoomInventoryQuote, quote models.RoomInventoryQuote) (int, bool) {
	want := quoteDisplayKey(quote)
	found, count := -1, 0
	for i, o := range options {
		if quoteDisplayKey(o) != want || !sameRateTerms(o, quote) {
			continue
		}
		if quote.RateID != "" && o.RateID == quote.RateID {
			return i, true
		}
		found = i
		count++
	}
	return found, count == 1
}

// combineSameRate merges two sightings of one rate. The verified sighting is
// kept, so a duplicate never erases a verified rate, and each rate term either
// sighting knew is kept, so later rates can still be told apart. changed is
// false when the result equals prior.
func combineSameRate(prior, quote models.RoomInventoryQuote) (models.RoomInventoryQuote, bool) {
	kept, donor := prior, quote
	if quote.PriceConfidence == models.PriceConfidenceVerified && prior.PriceConfidence != models.PriceConfidenceVerified {
		kept, donor = quote, prior
	}
	if kept.RateID == "" {
		kept.RateID = donor.RateID
	}
	if strings.TrimSpace(kept.Board) == "" {
		kept.Board = donor.Board
	}
	if kept.BreakfastIncluded == nil {
		kept.BreakfastIncluded = donor.BreakfastIncluded
	}
	same := kept.RateID == prior.RateID && kept.Board == prior.Board &&
		kept.BreakfastIncluded == prior.BreakfastIncluded && kept.PriceConfidence == prior.PriceConfidence
	return kept, !same
}

// quoteDisplayKey is the part of a quote a traveller sees: seller, room, rate
// name, currency, prices and cancellation policy.
func quoteDisplayKey(q models.RoomInventoryQuote) string {
	return strings.ToLower(strings.Join([]string{
		q.Provider,
		q.ProviderRoomName,
		q.ProviderRateName,
		q.Currency,
		strconv.FormatFloat(q.NightlyPrice, 'f', -1, 64),
		strconv.FormatFloat(q.TotalPrice, 'f', -1, 64),
		q.CancellationPolicy,
	}, "|"))
}

// Same seller and amount alone cannot identify a rate. Preserve each channel,
// link, party and distinct condition. A verified total can still supersede its
// unverified twin if the only difference is newly confirmed tax inclusion.
func sameRateTerms(a, b models.RoomInventoryQuote) bool {
	sameFlag := func(a, b *bool) bool {
		return a == b || a != nil && b != nil && *a == *b
	}
	if a.PriceScope != b.PriceScope || a.PriceDerived != b.PriceDerived || a.Source != b.Source || a.ProviderURL != b.ProviderURL || a.MatchConfidence != b.MatchConfidence ||
		a.OccupancyAdults != b.OccupancyAdults || a.Rooms != b.Rooms || !slices.Equal(a.OccupancyChildren, b.OccupancyChildren) ||
		a.TaxesAndFees != b.TaxesAndFees || !sameFlag(a.Refundable, b.Refundable) || !sameFlag(a.FreeCancellation, b.FreeCancellation) {
		return false
	}
	if a.PriceBasis != b.PriceBasis || !sameFlag(a.TaxesFeesIncluded, b.TaxesFeesIncluded) {
		verifiedTwin := func(plain, verified models.RoomInventoryQuote) bool {
			return plain.PriceBasis == models.PriceBasisRoomTotal && plain.TaxesFeesIncluded == nil &&
				verified.PriceBasis == models.PriceBasisTaxInclusiveTotal && verified.TaxesFeesIncluded != nil &&
				*verified.TaxesFeesIncluded && verified.PriceConfidence == models.PriceConfidenceVerified
		}
		if !verifiedTwin(a, b) && !verifiedTwin(b, a) {
			return false
		}
	}
	if a.RateID != "" && b.RateID != "" && a.RateID != b.RateID {
		return false
	}
	ab, bb := strings.TrimSpace(a.Board), strings.TrimSpace(b.Board)
	if ab != "" && bb != "" && !strings.EqualFold(ab, bb) {
		return false
	}
	if a.BreakfastIncluded != nil && b.BreakfastIncluded != nil && *a.BreakfastIncluded != *b.BreakfastIncluded {
		return false
	}
	return true
}
