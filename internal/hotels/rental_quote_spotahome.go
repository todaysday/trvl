package hotels

import (
	"context"
	"fmt"
	"math"

	"github.com/MikkoParkkola/trvl/internal/models"
)

// This is the public listing's Quotation query, not a booking operation.
// The API bills according to each landlord's contract and reports that
// contract's complete rent independently of its displayed monthly price.
const spotahomeQuoteQuery = `query Quotation($input:PricingInput!){pricing:getQuotation(input:$input){
 checkIn checkOut startContractDate endContractDate landlordContractType
 totalContractValue currencyCode monthlyPrice tenantFeeGross adminFee vat
 securityDeposit securityDepositType tenantPayments reservationPrice
 tenantPaymentsWithCoverage{downPaymentFrom downPaymentTo downPaymentDays payments{amount days from to}}
}}`

func rentalSpotahomeQuote(ctx context.Context, facts map[string]any, ref models.SourceRef, opts RentalDetailOptions) error {
	if available, ok := facts["available"].(bool); ok && !available {
		return nil
	}
	data, err := rentalGraphQL(ctx, ref, "/marketplace/graphql", spotahomeQuoteQuery, map[string]any{"input": map[string]any{
		"listingId": RentalListingKey(ref), "checkInDate": opts.CheckIn, "checkOutDate": opts.CheckOut, "contractDurationType": "temporal",
	}})
	if err != nil {
		return err
	}
	return applySpotahomeQuote(facts, rentalPath(data, "pricing"), opts)
}

func applySpotahomeQuote(facts, quote map[string]any, opts RentalDetailOptions) error {
	if rentalText(quote["checkIn"]) != opts.CheckIn || rentalText(quote["checkOut"]) != opts.CheckOut {
		return fmt.Errorf("Spotahome did not confirm the requested quote dates")
	}
	facts["dated_quote"] = quote
	values := map[string]float64{}
	for _, field := range []string{"totalContractValue", "tenantFeeGross", "adminFee", "securityDeposit", "reservationPrice"} {
		n, ok := quote[field].(float64)
		if !ok || n < 0 || math.IsNaN(n) || math.IsInf(n, 0) {
			return fmt.Errorf("Spotahome supplied no valid %s", field)
		}
		values[field] = n
	}
	// The source UI divides tenantPayments by 100, but its rent, reservation,
	// admin fee and deposit fields are already in major currency units.
	payments, ok := quote["tenantPayments"].([]any)
	if !ok {
		return fmt.Errorf("Spotahome supplied no payment schedule")
	}
	remaining := 0.0
	for _, raw := range payments {
		n, ok := raw.(float64)
		if !ok || n < 0 || math.IsNaN(n) || math.IsInf(n, 0) {
			return fmt.Errorf("Spotahome supplied an invalid remaining payment")
		}
		remaining += n / 100
	}
	rentAndFee := values["totalContractValue"] + values["tenantFeeGross"]
	if math.Abs(values["reservationPrice"]+remaining-rentAndFee) > .015 {
		return fmt.Errorf("Spotahome's reservation and remaining payments do not reconcile with the contract rent and booking fee")
	}
	currency := rentalText(quote["currencyCode"])
	if !rentalSetTotal(facts, opts, rentAndFee+values["adminFee"], currency) {
		return fmt.Errorf("Spotahome supplied no positive full-contract cost")
	}
	depositType := rentalText(quote["securityDepositType"])
	deposit := map[string]any{"raw_value": quote["securityDeposit"], "type": depositType, "refundable": nil}
	// Source BookNowCardNotAvailable's deposit formatter uses month fractions
	// only for an undated bookingConditions value. With a resolved quotation it
	// formats securityDeposit as currency, including type=percentage. Paris
	// and notDefined have separate legal/unknown displays instead of amounts.
	if rentalText(rentalPath(facts, "lease_terms")["cityId"]) != "paris" {
		switch depositType {
		case "fixed", "percentage":
			deposit["amount"], deposit["currency"], deposit["basis"] = values["securityDeposit"], currency, "source_calculated_for_dates"
		case "noSecurityDeposit":
			if values["securityDeposit"] == 0 {
				deposit["amount"], deposit["currency"], deposit["basis"] = 0.0, currency, "no_deposit"
			}
		}
	}
	facts["security_deposit"] = deposit
	stay := rentalMap(facts["stay_quote"])
	// The reservation price is the only confirmed payment stage. The
	// deposit and admin fee have no explicit due dates in this quotation.
	stay["upfront_payment"] = values["reservationPrice"]
	stay["contract_check_in"], stay["contract_check_out"] = quote["startContractDate"], quote["endContractDate"]
	stay["price_components"] = map[string]any{"rent": values["totalContractValue"], "booking_fee": values["tenantFeeGross"], "admin_fee": values["adminFee"]}
	stay["deposits_included"] = false
	stay["occupancy_verified"] = facts["room_occupancy_verified"]
	stay["price_note"] = "Full quoted contract rent plus booking and admin fees, reconciled against reservation and remaining payments. The security deposit is separate. Utilities and any local taxes outside this quote, guest-specific charges and tenant eligibility remain unverified."
	return nil
}
