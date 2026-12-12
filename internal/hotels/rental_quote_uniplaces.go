package hotels

import (
	"fmt"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
)

// The public, dated offer page embeds the result of its own pricing request.
// Example: https://www.uniplaces.com/accommodation/lisbon/157172?move-in=2027-03-01&move-out=2027-07-31&guests=1
// Do not call the credential-gated core pricing API. The SSR request, offer
// version, guest count and billing schedule must all identify this stay.
func rentalUniplacesQuote(facts map[string]any, ref models.SourceRef, body []byte, opts RentalDetailOptions) error {
	if facts["available"] == false {
		return nil
	}
	page := rentalScript(body, "__NEXT_DATA__")
	offerState := rentalPath(page, "props", "pageProps", "initialState", "offer")
	offer := rentalPath(offerState, "offerAggregate", "accommodation_offer")
	if spotahomeString(offer["id"]) != RentalListingKey(ref) {
		return fmt.Errorf("Uniplaces pricing identifies another offer")
	}
	details := rentalPath(offerState, "priceDetails")
	quote := rentalPath(details, "data")
	if quote == nil {
		facts["quote_notice"] = "Uniplaces did not embed a dated quote in this public offer page. Its authenticated core pricing API is not used."
		if value := details["error"]; value != nil {
			facts["source_quote_error"] = value
		}
		return nil
	}
	request := rentalPath(details, "request")
	requestedDates := rentalPath(request, "move_in_out")
	version, hasVersion := rentalMinorAmount(offer["version"])
	requestedVersion, hasRequestedVersion := rentalMinorAmount(request["offer_version"])
	if spotahomeString(request["offer_id"]) != RentalListingKey(ref) || !hasVersion || !hasRequestedVersion || version != requestedVersion ||
		rentalNumber(request["guests"]) != float64(opts.guests()) || rentalQuotedDate(requestedDates["start"]) != opts.CheckIn ||
		rentalQuotedDate(requestedDates["end"]) != rentalInclusiveEnd(opts.CheckOut) {
		return fmt.Errorf("Uniplaces did not confirm the requested offer version, dates and guests")
	}
	facts["source_quote_request"] = request
	return applyUniplacesQuote(facts, quote, offer, opts)
}

func applyUniplacesQuote(facts, quote, offer map[string]any, opts RentalDetailOptions) error {
	currency := rentalText(rentalPath(quote, "contract_value")["currency_code"])
	if !bluegroundCurrencyRe.MatchString(currency) || rentalText(rentalPath(offer, "reference_price")["currency_code"]) != currency {
		return fmt.Errorf("Uniplaces supplied inconsistent quote currencies")
	}
	values := map[string]int64{}
	for key, raw := range map[string]any{
		"rent": quote["contract_value"], "tenant_fee": rentalPath(quote, "fee", "values")["total"],
		"admin_fee": rentalPath(quote, "admin_fee")["value"], "deposit": rentalPath(quote, "deposit")["value"],
		"on_booking": rentalPath(quote, "payments")["on_booking"], "on_move_in": rentalPath(quote, "payments")["on_move_in"],
		"during_stay": rentalPath(quote, "payments")["during_stay"],
	} {
		amount, err := rentalMoneyValue(raw, currency)
		if err != nil {
			return fmt.Errorf("Uniplaces %s: %w", key, err)
		}
		values[key] = amount
	}
	contract := rentalPath(quote, "start_end")
	start, end := rentalQuotedDate(contract["start"]), rentalQuotedDate(contract["end"])
	if start == "" || end == "" || start > opts.CheckIn || end < rentalInclusiveEnd(opts.CheckOut) {
		return fmt.Errorf("Uniplaces contract dates do not cover the requested stay")
	}
	if err := uniplacesRentSchedule(quote, currency, start, end, values["rent"]); err != nil {
		return err
	}
	known := values["rent"] + values["tenant_fee"] + values["admin_fee"]
	if values["rent"] <= 0 || values["on_booking"]+values["on_move_in"]+values["during_stay"] != known+values["deposit"] {
		return fmt.Errorf("Uniplaces's rent, fees, deposit and complete payment schedule do not reconcile")
	}
	facts["dated_quote"] = quote
	deposit := rentalMinorDeposit(values["deposit"], currency, nil)
	deposit["pay_to"] = rentalPath(quote, "deposit")["pay_to"]
	facts["security_deposit"] = deposit
	unresolved := uniplacesUnresolvedCosts(offer, opts)
	if rentalPath(quote, "admin_fee")["exact_value"] != true {
		unresolved = append(unresolved, "The source has not confirmed an exact admin fee.")
	}
	stay := rentalKnownCost(facts, opts, currency, values["rent"], known, "partial")
	if len(unresolved) == 0 {
		if !rentalSetTotal(facts, opts, float64(known)/100, currency) {
			return fmt.Errorf("Uniplaces supplied no positive full-contract cost")
		}
		stay = rentalMap(facts["stay_quote"])
		stay["source_rent_total"], stay["known_cost_total"] = float64(values["rent"])/100, float64(known)/100
		stay["source_end_date_inclusive"] = rentalInclusiveEnd(opts.CheckOut)
	}
	stay["contract_start_date"], stay["contract_end_date_inclusive"] = start, end
	// These three stages already include any deposit payable at that time.
	// Their sum is cash paid over the lease, not an additional expense.
	stay["upfront_payment"] = float64(values["on_booking"]) / 100
	stay["move_in_payment"] = float64(values["on_move_in"]) / 100
	stay["during_stay_payment"] = float64(values["during_stay"]) / 100
	stay["source_amount_unit"], stay["source_amount_scale"] = "minor_currency_unit", 100
	stay["price_components"] = map[string]any{"rent": float64(values["rent"]) / 100, "tenant_fee": float64(values["tenant_fee"]) / 100, "admin_fee": float64(values["admin_fee"]) / 100}
	stay["deposits_included"], stay["unresolved_costs"] = false, unresolved
	stay["published_mandatory_costs_known"] = len(unresolved) == 0
	stay["party_pricing_verified"] = opts.Pets == 0 && opts.Infants == 0 && len(opts.ChildrenAges) == 0
	stay["occupancy_verified"] = facts["room_occupancy_verified"]
	stay["price_note"] = "Source full contract rent plus tenant and admin fees, reconciled against the rent schedule and all payment stages. The billed contract can extend beyond the requested stay. Deposit, any unresolved bills or landlord charges, local taxes and tenant eligibility are separate; this does not confirm booking availability."
	return nil
}

func uniplacesRentSchedule(quote map[string]any, currency, start, end string, expected int64) error {
	rows, ok := rentalPath(quote, "rents")["items"].([]any)
	if !ok || len(rows) == 0 || len(rows) > 2400 {
		return fmt.Errorf("Uniplaces supplied no bounded rent schedule")
	}
	next, _ := time.Parse("2006-01", start[:7])
	last := end[:7]
	total := int64(0)
	for _, raw := range rows {
		row := rentalMap(raw)
		if rentalNumber(row["year"]) != float64(next.Year()) || rentalNumber(row["month"]) != float64(next.Month()) || next.Format("2006-01") > last {
			return fmt.Errorf("Uniplaces supplied a duplicate, missing or unexpected rental month")
		}
		amount, err := rentalMoneyValue(row["value"], currency)
		if err != nil {
			return fmt.Errorf("Uniplaces rent schedule: %w", err)
		}
		total += amount
		next = next.AddDate(0, 1, 0)
	}
	if next.AddDate(0, -1, 0).Format("2006-01") != last || total != expected {
		return fmt.Errorf("Uniplaces rent schedule does not cover or reconcile with its full contract")
	}
	return nil
}

func uniplacesUnresolvedCosts(offer map[string]any, opts RentalDetailOptions) []string {
	unknown := []string{}
	bills := rentalPath(offer, "costs", "bills")
	if bills == nil || rentalPath(bills, "maximum")["capped"] != false {
		unknown = append(unknown, "Utility-bill coverage is missing or capped.")
	}
	for _, name := range []string{"water", "electricity", "gas", "internet"} {
		bill := rentalPath(bills, name)
		if bill["included"] != true || rentalPath(bill, "maximum")["capped"] != false {
			unknown = append(unknown, "The source has not included uncapped "+name+" charges.")
		}
	}
	policyCosts := rentalPath(offer, "contract", "landlord_policies", "costs")
	rawCosts, hasCosts := policyCosts["items"]
	costs, hasItems := rawCosts.([]any)
	if !hasCosts || rawCosts != nil && !hasItems {
		unknown = append(unknown, "The source omitted its landlord-policy cost schedule.")
	} else if len(costs) > 0 {
		unknown = append(unknown, "Additional landlord-policy costs are published outside the dated payment schedule.")
	}
	cleaning := rentalPath(offer, "costs", "services", "cleaning")
	cleaningType, hasCleaningType := cleaning["type"].(string)
	periodicity, hasPeriodicity := cleaning["periodicity"].(string)
	if !hasCleaningType || !hasPeriodicity || cleaningType != "included" && (cleaningType != "" || periodicity != "") {
		unknown = append(unknown, "The cleaning service has separate or unconfirmed charges.")
	}
	if opts.Pets > 0 {
		unknown = append(unknown, "The public pricing request does not price pets.")
	}
	return unknown
}
