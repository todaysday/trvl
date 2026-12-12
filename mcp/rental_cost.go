package mcp

import (
	"math"
	"time"
)

// rentalCost is the same compact projection for a shortlist and a freshly
// opened listing. KnownTotal excludes deposits. Only the confirmed tier has
// a verified party price with fees and taxes. A calendar match by itself
// establishes neither that price nor the traveller's eligibility to book.
type rentalCost struct {
	Tier               string   `json:"tier"`
	QuoteStatus        string   `json:"quote_status"`
	RequestedCheckOut  string   `json:"requested_check_out,omitempty"`
	RentalCheckOut     string   `json:"rental_check_out,omitempty"`
	RequestedNights    int      `json:"requested_nights,omitempty"`
	PaidNights         int      `json:"paid_nights,omitempty"`
	Currency           string   `json:"currency,omitempty"`
	KnownTotal         float64  `json:"known_total,omitempty"`
	Rent               float64  `json:"rent,omitempty"`
	KnownCharges       *float64 `json:"known_charges,omitempty"`
	Deposit            *float64 `json:"deposit,omitempty"`
	DepositRefundable  *bool    `json:"deposit_refundable,omitempty"`
	DepositEstimated   bool     `json:"deposit_estimated,omitempty"`
	KnownCashRequired  float64  `json:"known_cash_required,omitempty"`
	UpfrontPayment     *float64 `json:"upfront_payment,omitempty"`
	MoveInPayment      *float64 `json:"move_in_payment,omitempty"`
	DuringStayPayment  *float64 `json:"during_stay_payment,omitempty"`
	PaidNightly        float64  `json:"paid_nightly_price,omitempty"`
	EffectiveNightly   float64  `json:"effective_nightly_price,omitempty"`
	ComparableTotal    float64  `json:"comparable_total,omitempty"`
	ComparableCurrency string   `json:"comparable_currency,omitempty"`
	Unverified         []string `json:"unverified,omitempty"`
}

func rentalAmount(n float64) float64 {
	return math.Round(n*100) / 100
}

func projectRentalCost(facts map[string]any) *rentalCost {
	checked, _ := facts["checked_stay"].(map[string]any)
	start, end := argString(checked, "check_in"), argString(checked, "check_out")
	if start == "" || end == "" {
		return nil
	}
	requested := firstNonEmpty(argString(checked, "requested_check_out"), end)
	cost := &rentalCost{Tier: "incomplete", QuoteStatus: firstNonEmpty(argString(facts, "quote_status"), "unsupported"),
		RequestedCheckOut: requested, RentalCheckOut: end, RequestedNights: stayNights(start, requested)}
	if facts["available"] == false || facts["occupancy_matches_request"] == false || facts["lease_length_matches_request"] == false {
		cost.QuoteStatus = "unavailable"
		return cost
	}
	q, _ := facts["stay_quote"].(map[string]any)
	if argString(q, "check_in") != start || argString(q, "check_out") != end || argString(q, "currency") == "" {
		return cost
	}
	switch cost.QuoteStatus {
	case "ok":
		if facts["stay_price_verified"] == true {
			cost.KnownTotal = argFloat(q, "total_price", 0)
		}
	case "partial", "estimate":
		cost.KnownTotal = argFloat(q, "known_cost_total", 0)
	}
	if !(cost.KnownTotal > 0) || math.IsInf(cost.KnownTotal, 0) {
		cost.KnownTotal = 0
		return cost
	}
	cost.Currency = argString(q, "currency")
	// Spotahome supplies an exclusive checkout. Uniplaces supplies the
	// last billed day. Only a contract covering this lease can extend it.
	cost.PaidNights = stayNights(start, end)
	contract, checkout := argString(q, "contract_check_in"), argString(q, "contract_check_out")
	if first := argString(q, "contract_start_date"); first != "" {
		if last, err := time.Parse(time.DateOnly, argString(q, "contract_end_date_inclusive")); err == nil {
			contract, checkout = first, last.AddDate(0, 0, 1).Format(time.DateOnly)
		}
	}
	if contract != "" && contract <= start && checkout >= end {
		cost.PaidNights = max(cost.PaidNights, stayNights(contract, checkout))
	}
	cost.PaidNightly = rentalAmount(cost.KnownTotal / float64(cost.PaidNights))
	cost.EffectiveNightly = rentalAmount(cost.KnownTotal / float64(cost.RequestedNights))
	q["requested_check_out"], q["rental_check_out"] = requested, end
	q["requested_nights"], q["paid_nights"] = cost.RequestedNights, cost.PaidNights
	if facts["stay_price_verified"] == true {
		q["paid_nightly_price"], q["effective_nightly_price"] = cost.PaidNightly, cost.EffectiveNightly
	}

	components, _ := q["price_components"].(map[string]any)
	cost.Rent = argFloat(q, "source_rent_total", argFloat(components, "rent", 0))
	if cost.Rent > 0 && cost.Rent <= cost.KnownTotal {
		charges := rentalAmount(cost.KnownTotal - cost.Rent)
		cost.KnownCharges = &charges
	}
	cost.addDeposits(q, facts)
	// A payment schedule partitions cash flow. Never add it to the cost.
	// An explicit zero is different from an unknown due date or amount.
	payment := func(key string) *float64 {
		amount := argFloat(q, key, -1)
		if amount >= 0 && !math.IsInf(amount, 0) {
			return &amount
		}
		return nil
	}
	cost.UpfrontPayment = payment("upfront_payment")
	cost.MoveInPayment = payment("move_in_payment")
	cost.DuringStayPayment = payment("during_stay_payment")
	for _, field := range []string{"fees_included", "taxes_included", "party_pricing_verified", "occupancy_verified"} {
		if q[field] != true {
			cost.Unverified = append(cost.Unverified, field)
		}
	}
	if q["published_mandatory_costs_known"] == false || facts["terms_error"] != nil {
		cost.Unverified = append(cost.Unverified, "mandatory_charges")
	} else if cost.QuoteStatus == "ok" && len(cost.Unverified) == 0 {
		cost.Tier = "confirmed"
	} else if q["published_mandatory_costs_known"] == true || q["fees_included"] == true && q["taxes_included"] == true {
		cost.Tier = "estimate"
	}
	return cost
}

// Anyplace already sums refundable pet and security deposits. HousingAnywhere
// can have multiple deposit lines, including the security deposit reported
// separately. Never add that line twice or treat missing money as zero.
func (cost *rentalCost) addDeposits(q, facts map[string]any) {
	if sum := argFloat(q, "refundable_deposit_total", -1); sum >= 0 && q["refundable_deposits_included"] == false {
		refundable := true
		cost.Deposit, cost.DepositRefundable = &sum, &refundable
	} else {
		rows, _ := facts["deposits"].([]map[string]any)
		if len(rows) == 0 {
			d, _ := facts["security_deposit"].(map[string]any)
			rows = []map[string]any{d}
		}
		total := 0.0
		allRefundable := true
		for _, d := range rows {
			amount := argFloat(d, "amount", -1)
			unit := argString(d, "amount_unit")
			if amount < 0 || argString(d, "currency") != cost.Currency || unit != "" && unit != "major_currency_unit" {
				return
			}
			total += amount
			allRefundable = allRefundable && d["refundable"] == true
			cost.DepositEstimated = cost.DepositEstimated || d["is_estimate"] == true
		}
		cost.Deposit = &total
		if allRefundable {
			cost.DepositRefundable = &allRefundable
		}
	}
	cost.KnownCashRequired = rentalAmount(cost.KnownTotal + *cost.Deposit)
}
