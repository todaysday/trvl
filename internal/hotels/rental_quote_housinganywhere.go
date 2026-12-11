package hotels

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/MikkoParkkola/trvl/internal/models"
)

// The anonymous listing client uses this read-only estimate, not a booking:
// https://housinganywhere.com/dist/ha-pages-Listing-index-ts-6425d4efb082596b.bundle.js
// Its API method is published in /dist/app-9116aab49e3ab1cb.bundle.js.
// startDate/endDate are inclusive rental dates; amounts are integer cents.
func rentalHousingAnywhereQuote(ctx context.Context, facts map[string]any, ref models.SourceRef, opts RentalDetailOptions) error {
	if facts["available"] == false {
		return nil
	}
	if facts["terms_error"] != nil {
		return fmt.Errorf("HousingAnywhere supplied inconsistent listing terms")
	}
	id, err := strconv.ParseInt(strings.TrimPrefix(RentalListingKey(ref), "ut"), 10, 64)
	if err != nil || id <= 0 {
		return fmt.Errorf("HousingAnywhere requires the original numeric unit identity")
	}
	u, _ := url.Parse(ref.URL)
	u.Path, u.RawPath, u.RawQuery = "/api/v2/bookings/rental-conditions/estimate", "", ""
	body, _ := json.Marshal(map[string]any{
		"source": map[string]any{"unitTypeId": id}, "startDate": opts.CheckIn, "endDate": rentalInclusiveEnd(opts.CheckOut),
	})
	site := rentalSites[ref.Source]
	if err := site.limiter.Wait(ctx); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", site.userAgent)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	response, err := rentalDetailClient(ref).Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("HousingAnywhere rental estimate returned HTTP %d", response.StatusCode)
	}
	const limit = 16 << 20
	raw, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil || len(raw) > limit {
		return fmt.Errorf("HousingAnywhere rental estimate is incomplete or too large")
	}
	var quote map[string]any
	if json.Unmarshal(raw, &quote) != nil || quote == nil {
		return fmt.Errorf("HousingAnywhere supplied an invalid rental estimate")
	}
	return applyHousingAnywhereQuote(facts, quote, opts)
}

func applyHousingAnywhereQuote(facts, quote map[string]any, opts RentalDetailOptions) error {
	if rentalQuotedDate(quote["startDate"]) != opts.CheckIn || rentalQuotedDate(quote["endDate"]) != rentalInclusiveEnd(opts.CheckOut) {
		return fmt.Errorf("HousingAnywhere did not confirm the requested rental dates")
	}
	currency := rentalText(quote["currency"])
	if !bluegroundCurrencyRe.MatchString(currency) || rentalText(rentalPath(facts, "lease_terms")["currency"]) != currency {
		return fmt.Errorf("HousingAnywhere supplied inconsistent estimate currencies")
	}
	values := map[string]int64{}
	for _, key := range []string{"contractValue", "tenantFee", "firstInstalment", "bookingAmount"} {
		amount, ok := rentalMinorAmount(quote[key])
		if !ok {
			return fmt.Errorf("HousingAnywhere supplied no valid %s", key)
		}
		values[key] = amount
	}
	rents, ok := quote["instalments"].([]any)
	if !ok || len(rents) > 2400 {
		return fmt.Errorf("HousingAnywhere supplied no bounded rent schedule")
	}
	total := values["firstInstalment"]
	for _, raw := range rents {
		row := rentalMap(raw)
		amount, valid := rentalMinorAmount(row["amount"])
		if !valid || rentalText(row["instalmentType"]) != "rent" || rentalCalendarDate(row["dueDate"]) == "" {
			return fmt.Errorf("HousingAnywhere supplied an invalid rent instalment")
		}
		total += amount
	}
	if total <= 0 || total != values["contractValue"] || values["bookingAmount"] != values["firstInstalment"]+values["tenantFee"] {
		return fmt.Errorf("HousingAnywhere's contract rent, instalments and first booking payment do not reconcile")
	}
	if _, ok := quote["isEstimated"].(bool); !ok {
		return fmt.Errorf("HousingAnywhere omitted the estimate status")
	}
	facts["dated_quote"] = quote
	known, charges, unresolved, other, deposits := housingAnywhereCosts(quote)
	stay := rentalKnownCost(facts, opts, currency, total, total+values["tenantFee"]+known, "estimate")
	stay["source_is_estimated"] = quote["isEstimated"]
	stay["price_components"] = map[string]any{"rent": float64(total) / 100, "tenant_fee": float64(values["tenantFee"]) / 100, "required_one_off_costs": charges}
	stay["unresolved_costs"], stay["other_published_costs"] = unresolved, other
	stay["published_mandatory_costs_known"] = len(unresolved) == 0
	stay["source_booking_payment"] = float64(values["bookingAmount"]) / 100
	stay["price_note"] = "Source-calculated full-period rent, tenant fee and exact required one-off charges. The endpoint returns an estimate, not a verified checkout total. Deposits, optional or unconfirmed costs and unresolved recurring charges are separate; guest-specific pricing and eligibility remain unverified."
	facts["deposits"] = deposits
	for _, deposit := range deposits {
		if deposit["name"] == "security-deposit" {
			facts["security_deposit"] = deposit
		}
	}
	return nil
}

// Do not multiply monthly utility/other charges by a guessed month count.
// The estimate supplies a complete rent schedule, but not those schedules.
func housingAnywhereCosts(quote map[string]any) (int64, []map[string]any, []map[string]any, []map[string]any, []map[string]any) {
	costs := rentalMap(quote["costs"])
	known := int64(0)
	charges, unresolved, other, deposits := []map[string]any{}, []map[string]any{}, []map[string]any{}, []map[string]any{}
	if costs == nil {
		unresolved = append(unresolved, map[string]any{"reason": "The source omitted its additional-cost schedule."})
	}
	if len(costs) > 1000 {
		return 0, charges, []map[string]any{{"reason": "The source additional-cost schedule exceeds the supported limit."}}, other, deposits
	}
	keys := make([]string, 0, len(costs))
	for key := range costs {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		cost := rentalMap(costs[key])
		entry := map[string]any{"name": key, "source_cost": cost, "currency": quote["currency"]}
		amount, valid := rentalMinorAmount(cost["value"])
		if valid {
			entry["amount"] = float64(amount) / 100
		}
		required, hasRequired := cost["required"].(bool)
		if hasRequired && !required {
			other = append(other, entry)
			continue
		}
		payer := rentalText(cost["payableBy"])
		if hasRequired && (payer == "included-in-rent" || payer == "landlord") {
			continue
		}
		refundable, hasRefundable := cost["refundable"].(bool)
		estimated, hasEstimated := cost["isEstimated"].(bool)
		if !hasRequired || !hasRefundable || !hasEstimated || !valid || payer != "tenant" {
			unresolved = append(unresolved, entry)
			continue
		}
		entry["refundable"], entry["is_estimate"] = refundable, estimated
		frequency := rentalText(cost["payableAt"])
		if refundable {
			deposits = append(deposits, entry)
			continue
		}
		if estimated || frequency != "move-in" && frequency != "move-out" {
			unresolved = append(unresolved, entry)
			continue
		}
		known += amount
		charges = append(charges, entry)
	}
	return known, charges, unresolved, other, deposits
}
