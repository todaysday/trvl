package hotels

import (
	"context"
	"math"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/destinations"
	"github.com/MikkoParkkola/trvl/internal/models"
)

// nativeBudget rounds outwards only after conversion to the source's price unit.
func nativeBudget(ctx context.Context, opts HotelSearchOptions, currency string, units int) (int, int, bool) {
	from := strings.ToUpper(opts.Currency)
	if from == "" || currency == "" || opts.MaxPrice <= 0 || units <= 0 {
		return 0, 0, false
	}
	rate, code := destinations.ConvertCurrency(ctx, 1, from, currency)
	if code != currency || rate <= 0 {
		return 0, 0, false
	}
	scale := rate * float64(units)
	lo, hi := math.Floor(opts.MinPrice*scale), math.Ceil(opts.MaxPrice*scale)
	if !(lo >= 0 && hi >= lo && hi <= math.MaxInt32) {
		return 0, 0, false
	}
	return int(lo), int(hi), true
}

// partitionBudget applies the regular property filters before classifying rates.
// Recheck the headline after room enrichment, not just the initial listing.
func partitionBudget(ctx context.Context, rows []models.HotelResult, opts HotelSearchOptions, unknown *[]models.HotelResult) ([]models.HotelResult, int, int) {
	if !opts.SeparateUnverified {
		return filterHotelRows(rows, opts)
	}
	property := opts
	property.MinPrice, property.MaxPrice = 0, 0
	rows, farther, _ := filterHotelRows(rows, property)
	matches := rows[:0]
	nights := 0
	if start, end, ok := stayDates(opts); ok {
		nights = int(end.Sub(start).Hours() / 24)
	}
	conv := trustConverter(ctx)
	for _, h := range rows {
		reason := budgetReason(h, opts, nights)
		if len(h.Sources) > 1 && h.PriceBasis != models.PriceBasisMonthly {
			// A cheaper out-of-range headline can hide an eligible seller.
			var eligible models.HotelSources
			var unverified *models.HotelResult
			for _, src := range h.Sources {
				if src.Price <= 0 || (src.MatchesRequest != nil && !*src.MatchesRequest) {
					continue
				}
				candidate := h
				candidate.PriceWarnings = nil
				candidate.Sources = models.HotelSources{src}
				models.FinalizeHotelResultPriceTrust(&candidate, opts.Currency, time.Now(), conv)
				candidate.ComparablePrice = 0
				switch why := budgetReason(candidate, opts, nights); why {
				case "":
					eligible = append(eligible, src)
				case "outside":
					continue
				default:
					if unverified == nil {
						unverified = &candidate
					}
				}
			}
			if len(eligible) > 0 {
				h.Sources = eligible
				models.FinalizeHotelResultPriceTrust(&h, opts.Currency, time.Now(), conv)
				h.ComparablePrice = h.Price
				reason = budgetReason(h, opts, nights)
			} else if reason == "outside" && unverified != nil {
				h = *unverified
				reason = budgetReason(h, opts, nights)
			}
		}
		if h.OriginalCurrency != "" {
			h.ExchangeRateDate = destinations.SearchRateDate(ctx)
		}
		switch reason {
		case "":
			matches = append(matches, h)
		case "outside":
			continue
		default:
			h.PriceReason = reason
			h.OriginalSection = "hotels"
			*unknown = append(*unknown, h)
		}
	}
	return matches, farther, 0
}

func budgetReason(h models.HotelResult, opts HotelSearchOptions, nights int) string {
	if h.Price <= 0 || h.PriceProvenance == models.PriceUnavailable {
		return "missing_price"
	}
	if !strings.EqualFold(h.Currency, opts.Currency) {
		return "currency_mismatch"
	}
	if h.PriceBasis == models.PriceBasisMonthly {
		if h.PerNightKey <= 0 {
			return "incomplete_quote"
		}
		if h.PerNightKey < opts.MinPrice || h.PerNightKey > opts.MaxPrice {
			return "outside"
		}
		return ""
	}
	if nights == 0 {
		if h.NightlyPrice <= 0 && h.PriceBasis != models.PriceBasisRoomNightly {
			return "unknown_basis"
		}
		nightly, _ := h.StayPrices(0)
		if nightly < opts.MinPrice || nightly > opts.MaxPrice {
			return "outside"
		}
		return ""
	}
	_, total := h.StayPrices(nights)
	if total <= 0 || h.PriceForRanking() <= 0 {
		return "unknown_basis"
	}
	if total < opts.MinPrice*float64(nights) || total > opts.MaxPrice*float64(nights) {
		return "outside"
	}
	return ""
}
