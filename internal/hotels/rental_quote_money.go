package hotels

import (
	"encoding/json"
	"fmt"
	"math"
	"time"
)

// These providers' public clients format integer hundredths of currency.
// Missing, negative, fractional and non-finite amounts must not become zero.
func rentalMinorAmount(value any) (int64, bool) {
	var amount float64
	switch v := value.(type) {
	case float64:
		amount = v
	case json.Number:
		var err error
		amount, err = v.Float64()
		if err != nil {
			return 0, false
		}
	default:
		return 0, false
	}
	// Well below JSON's exact integer boundary, including any bounded sums.
	if amount < 0 || amount > 1e12 || math.IsNaN(amount) || math.IsInf(amount, 0) || amount != math.Trunc(amount) {
		return 0, false
	}
	return int64(amount), true
}

// Keep raw cents local to provider payloads. Public deposit amounts use the
// same unit as rent whether a dated calculator was available or not.
func rentalMinorDeposit(minor int64, currency string, refundable any) map[string]any {
	return map[string]any{"amount": float64(minor) / 100, "amount_unit": "major_currency_unit",
		"currency": currency, "refundable": refundable}
}

func rentalMoneyValue(value any, currency string) (int64, error) {
	money := rentalMap(value)
	amount, ok := rentalMinorAmount(money["amount"])
	if !ok || rentalText(money["currency_code"]) != currency {
		return 0, fmt.Errorf("missing amount or inconsistent quote currency")
	}
	return amount, nil
}

func rentalQuotedDate(value any) string {
	text := rentalText(value)
	for _, layout := range []string{time.DateOnly, "2006-01-02 15:04:05", time.RFC3339} {
		date, err := time.Parse(layout, text)
		if err == nil && date.Hour() == 0 && date.Minute() == 0 && date.Second() == 0 && date.Nanosecond() == 0 {
			return date.Format(time.DateOnly)
		}
	}
	return ""
}

// trvl's check_out is exclusive; these rental contracts charge through the
// provider's inclusive move-out/end date, including leap and month-end days.
func rentalInclusiveEnd(checkOut string) string {
	date, err := time.Parse(time.DateOnly, checkOut)
	if err != nil {
		return ""
	}
	return date.AddDate(0, 0, -1).Format(time.DateOnly)
}

func rentalInclusiveOptions(opts RentalDetailOptions) RentalDetailOptions {
	if opts.CheckOut != "" {
		opts.CheckOut = rentalInclusiveEnd(opts.CheckOut)
	}
	return opts
}

// A source estimate is useful evidence, but has no comparable total_price
// or nightly_price and cannot pass the stay_price_verified gate.
func rentalKnownCost(facts map[string]any, opts RentalDetailOptions, currency string, rent, known int64, status string) map[string]any {
	ci, _ := time.Parse(time.DateOnly, opts.CheckIn)
	co, _ := time.Parse(time.DateOnly, opts.CheckOut)
	stay := map[string]any{
		"check_in": opts.CheckIn, "check_out": opts.CheckOut, "nights": int(co.Sub(ci).Hours() / 24),
		"source_rent_total": float64(rent) / 100, "known_cost_total": float64(known) / 100, "currency": currency,
		"source_amount_unit": "minor_currency_unit", "source_amount_scale": 100,
		"source_start_date": opts.CheckIn, "source_end_date_inclusive": rentalInclusiveEnd(opts.CheckOut),
		"taxes_included": nil, "fees_included": nil, "deposits_included": false,
		"party_pricing_verified": false, "is_estimate": status == "estimate",
	}
	facts["stay_quote"], facts["quote_status"], facts["stay_price_verified"] = stay, status, false
	return stay
}
