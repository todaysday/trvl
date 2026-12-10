package models

import "strings"

// StayPrices returns amounts for the same party in the quote currency.
// An explicit stay total can include charges absent from the nightly rate.
// Never multiply that total by the number of nights, or infer a unit for
// a bare lead-in or a monthly rent.
func (h HotelResult) StayPrices(nights int) (nightly, total float64) {
	if h.PriceBasis == PriceBasisMonthly {
		return 0, 0
	}
	nightly, total = h.NightlyPrice, h.TotalPrice
	if nightly == 0 && total == 0 {
		basis := h.PriceBasis
		if basis == "" && h.PriceConfidence == "" {
			// Before price metadata existed HotelResult.Price meant a night.
			basis = PriceBasisRoomNightly
		}
		return NormalizeHotelPriceForNights(h.Price, basis, nights)
	}
	if nights > 0 {
		if total == 0 {
			total = nightly * float64(nights)
		} else if nightly == 0 {
			nightly = total / float64(nights)
		}
	}
	return nightly, total
}

// StayCostForRanking compares whole stays, using the exchange rate already
// obtained for the headline. It does not alter either quoted amount.
func (h HotelResult) StayCostForRanking(nights int) float64 {
	_, total := h.StayPrices(nights)
	if h.Price > 0 && h.ComparablePrice > 0 {
		return total * (h.ComparablePrice / h.Price)
	}
	return total
}

// CheapestHotelStay selects a dated estimate for a combined trip. A required
// currency means the caller will add prices without a further FX step.
// With no requested currency, prefer the comparable cohort, or stick to one
// quote currency when no conversion succeeded.
func CheapestHotelStay(rows []HotelResult, nights int, currency string) HotelResult {
	var best HotelResult
	var cost float64
	for _, h := range rows {
		if h.Price <= 0 || currency != "" && !strings.EqualFold(currency, h.Currency) {
			continue
		}
		_, amount := h.StayPrices(nights)
		if amount <= 0 {
			continue
		}
		if currency == "" {
			amount = h.StayCostForRanking(nights)
			if cost > 0 && h.ComparablePrice <= 0 && (best.ComparablePrice > 0 || !strings.EqualFold(best.Currency, h.Currency)) {
				continue
			}
		}
		if cost == 0 || amount < cost || currency == "" && h.ComparablePrice > 0 && best.ComparablePrice <= 0 {
			best, cost = h, amount
		}
	}
	return best
}
