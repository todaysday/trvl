package hotels

import (
	"context"
	"fmt"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
)

// Fixed read-only query used by the public listing page's getCostSummary:
// https://wunderflats.com/public/spa.1d55b4ba379b6da83b66.js
// It accepts published amounts, not a listing identity; therefore it supplies
// a source cost estimate, never a verified availability or checkout quote.
const wunderflatsCostSummaryQuery = `query costSummary($from:Date!,$to:Date!,$price:Int!,$deposit:Int!){
 costSummary(from:$from,to:$to,price:$price,deposit:$deposit){
 instalment months{month price} deposit rent
 }}`

func rentalWunderflatsQuote(ctx context.Context, facts map[string]any, ref models.SourceRef, body []byte, opts RentalDetailOptions) error {
	if facts["available"] == false {
		return nil
	}
	listing := rentalPath(rentalScript(body, "data-hydrant"), "pageData", "listing")
	if facts["listing_scope"] == "group" || listing["partOfGroup"] == true {
		facts["quote_notice"] = "Wunderflats redirected this unit to a building group. Group rent and fees cannot verify the selected unit's price or availability."
		return nil
	}
	if rentalText(listing["_id"]) != RentalListingKey(ref) {
		return fmt.Errorf("Wunderflats cost estimate identifies another listing")
	}
	fixed := rentalPath(listing, "pricing", "fixedTerm")
	rentalOption := rentalText(listing["rentalOption"])
	if rentalOption != "" && rentalOption != "MID_TERM" || listing["isUnlimited"] == true || rentalPath(listing, "pricing", "openEnded")["totalRent"] != nil ||
		!wunderflatsFixedRent(listing["monthlyPrices"]) || !wunderflatsFixedRent(fixed["monthlyPrices"]) {
		facts["quote_notice"] = "The public Wunderflats calculator cannot establish this seasonal, mixed or open-ended rental's full-period rent. Its published pricing terms are retained."
		return nil
	}
	price, validPrice := rentalMinorAmount(listing["price"])
	deposit, validDeposit := rentalMinorAmount(listing["deposit"])
	fixedRent, validFixed := rentalMinorAmount(fixed["rent"])
	currency := rentalText(listing["currency"])
	if !validPrice || price <= 0 || !validDeposit || !validFixed || fixedRent != price || !bluegroundCurrencyRe.MatchString(currency) {
		return fmt.Errorf("Wunderflats supplied no consistent fixed rent, deposit and currency")
	}
	variables := map[string]any{"from": opts.CheckIn, "to": rentalInclusiveEnd(opts.CheckOut), "price": price, "deposit": deposit}
	data, err := rentalGraphQL(ctx, ref, "/api/nexus", wunderflatsCostSummaryQuery, variables)
	if err != nil {
		return err
	}
	facts["source_quote_request"] = variables
	return applyWunderflatsEstimate(facts, rentalPath(data, "costSummary"), listing, opts)
}

func wunderflatsFixedRent(monthlyPrices any) bool {
	if monthlyPrices == nil {
		return true
	}
	switch values := monthlyPrices.(type) {
	case []any:
		return len(values) == 0
	case map[string]any:
		return len(values) == 0
	}
	return false
}

func applyWunderflatsEstimate(facts, quote, listing map[string]any, opts RentalDetailOptions) error {
	price, validPrice := rentalMinorAmount(listing["price"])
	deposit, validDeposit := rentalMinorAmount(listing["deposit"])
	quotedPrice, validQuotedPrice := rentalMinorAmount(quote["rent"])
	quotedDeposit, validQuotedDeposit := rentalMinorAmount(quote["deposit"])
	currency := rentalText(listing["currency"])
	if !validPrice || !validDeposit || !validQuotedPrice || !validQuotedDeposit || price != quotedPrice || deposit != quotedDeposit || !bluegroundCurrencyRe.MatchString(currency) {
		return fmt.Errorf("Wunderflats calculator did not preserve the source rent and deposit")
	}
	rows, ok := quote["months"].([]any)
	if !ok || len(rows) == 0 || len(rows) > 2400 {
		return fmt.Errorf("Wunderflats supplied no bounded rent schedule")
	}
	next, _ := time.Parse("2006-01", opts.CheckIn[:7])
	last := rentalInclusiveEnd(opts.CheckOut)[:7]
	total := int64(0)
	for _, raw := range rows {
		row := rentalMap(raw)
		amount, valid := rentalMinorAmount(row["price"])
		if !valid || rentalText(row["month"]) != next.Format("2006-01") || next.Format("2006-01") > last {
			return fmt.Errorf("Wunderflats supplied an invalid, duplicate or unexpected rental month")
		}
		total += amount
		next = next.AddDate(0, 1, 0)
	}
	if total <= 0 || next.AddDate(0, -1, 0).Format("2006-01") != last {
		return fmt.Errorf("Wunderflats rent schedule does not cover the complete requested period")
	}
	facts["dated_quote"] = quote
	facts["security_deposit"] = map[string]any{"amount": float64(deposit) / 100, "currency": currency, "refundable": true}
	components := map[string]any{"rent": float64(total) / 100}
	unknown, known := []string{}, total
	// fee is the landlord's percentage; sftValue is the tenant service fee.
	// https://wunderflats.com/en/help/post/75000054566
	for _, field := range []struct{ source, component string }{{"sftValue", "tenant_fee"}, {"finalCleaningFee", "final_cleaning_fee"}} {
		amount, valid := rentalMinorAmount(listing[field.source])
		if !valid {
			unknown = append(unknown, "The source has not confirmed "+field.component+".")
			continue
		}
		known += amount
		components[field.component] = float64(amount) / 100
	}
	if opts.Pets > 0 || opts.Infants > 0 || len(opts.ChildrenAges) > 0 {
		unknown = append(unknown, "The public calculator does not price pets or age-specific guest charges.")
	}
	stay := rentalKnownCost(facts, opts, currency, total, known, "estimate")
	stay["price_components"], stay["unresolved_costs"] = components, unknown
	stay["published_mandatory_costs_known"] = len(unknown) == 0
	stay["occupancy_verified"] = facts["room_occupancy_verified"]
	stay["price_note"] = "The source's public fixed-rent calculator supplies the complete monthly schedule, including partial months. Known tenant and final-cleaning fees are added; the landlord commission and refundable deposit are excluded. This calculator does not quote a listing or verify booking availability, eligibility or guest-specific pricing."
	return nil
}
