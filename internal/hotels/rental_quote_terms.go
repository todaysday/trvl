package hotels

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
	"golang.org/x/net/html"
)

// Published calendars and lease terms are useful independently of a quote.
// They must never turn an undated monthly advertisement into a stay total.
func rentalPublishedTerms(facts map[string]any, ref models.SourceRef, body []byte, opts RentalDetailOptions) error {
	switch ref.Source {
	case "housinganywhere":
		return rentalHousingAnywhereTerms(facts, ref, body, opts)
	case "uniplaces":
		return rentalUniplacesTerms(facts, ref, body, opts)
	case "wunderflats":
		return rentalWunderflatsTerms(facts, ref, body, opts)
	case "spotahome":
		return rentalSpotahomeTerms(facts, ref, body, opts)
	}
	return nil
}

func rentalMap(v any) map[string]any { m, _ := v.(map[string]any); return m }

func rentalPath(v any, keys ...string) map[string]any {
	m := rentalMap(v)
	for _, key := range keys {
		m = rentalMap(m[key])
	}
	return m
}

func rentalScript(body []byte, id string) map[string]any {
	z := html.NewTokenizer(bytes.NewReader(body))
	for token := z.Next(); token != html.ErrorToken; token = z.Next() {
		if token != html.StartTagToken {
			continue
		}
		tag := z.Token()
		if tag.Data != "script" {
			continue
		}
		for _, a := range tag.Attr {
			if a.Key == "id" && a.Val == id && z.Next() == html.TextToken {
				var data map[string]any
				if json.Unmarshal(z.Text(), &data) == nil {
					return data
				}
			}
		}
	}
	return nil
}

func rentalCopyTerms(facts, source map[string]any, keys ...string) {
	terms := map[string]any{}
	for _, key := range keys {
		if value := source[key]; value != nil {
			terms[key] = value
		}
	}
	facts["lease_terms"] = terms
	facts["eligibility_verified"] = false
}

func rentalUnavailable(facts map[string]any, reason string) {
	facts["available"], facts["quote_status"], facts["unavailable_reason"] = false, "unavailable", reason
}

func rentalLeaseLength(facts map[string]any, opts RentalDetailOptions, minimumDays, maximumDays, minimumMonths, maximumMonths int) bool {
	if opts.CheckIn == "" {
		return true
	}
	// Missing bounds do not establish that the stay satisfies a lease. As
	// with unknown capacity, keep discovery possible without claiming proof.
	if minimumDays <= 0 && maximumDays <= 0 && minimumMonths <= 0 && maximumMonths <= 0 {
		return true
	}
	ci, _ := time.Parse(time.DateOnly, opts.CheckIn)
	co, _ := time.Parse(time.DateOnly, opts.CheckOut)
	nights := int(co.Sub(ci).Hours() / 24)
	allowed := (minimumDays <= 0 || nights >= minimumDays) && (maximumDays <= 0 || nights <= maximumDays) &&
		(minimumMonths <= 0 || !co.Before(addCalendarMonths(ci, minimumMonths))) &&
		(maximumMonths <= 0 || !co.After(addCalendarMonths(ci, maximumMonths)))
	facts["lease_length_matches_request"] = allowed
	if !allowed {
		rentalUnavailable(facts, "The requested period does not satisfy the published minimum or maximum lease.")
	}
	return allowed
}

func rentalCalendarDate(value any) string {
	s := rentalText(value)
	if len(s) < 10 {
		return ""
	}
	s = s[:10]
	if _, err := time.Parse(time.DateOnly, s); err != nil || s < "1900-01-01" {
		return ""
	}
	return s
}

// Calendar bounds are preserved separately from eligibility and booking
// confirmation. Unknown intervals never establish availability.
func rentalPublishedCalendar(facts map[string]any, periods any, fromKey, toKey string, opts RentalDetailOptions) {
	if opts.CheckIn == "" {
		return
	}
	rows, ok := periods.([]any)
	if !ok {
		return
	}
	matches := false
	for _, raw := range rows {
		row := rentalMap(raw)
		start, end := rentalCalendarDate(row[fromKey]), rentalCalendarDate(row[toKey])
		if start == "" || end == "" {
			return
		}
		if start <= opts.CheckIn && end >= opts.CheckOut {
			matches = true
		}
	}
	facts["availability_checked"], facts["calendar_matches_request"] = true, matches
	if !matches {
		rentalUnavailable(facts, "The complete stay does not fit a published available period.")
	}
}

func rentalHousingAnywhereTerms(facts map[string]any, ref models.SourceRef, body []byte, opts RentalDetailOptions) error {
	marker := []byte("window.__PRELOADED_STATE__=")
	i := bytes.Index(body, marker)
	if i < 0 {
		// The embedded assignment uses spaces in some public pages.
		marker = []byte("window.__PRELOADED_STATE__ =")
		i = bytes.Index(body, marker)
	}
	if i < 0 {
		return nil
	}
	raw := bytes.TrimSpace(body[i+len(marker):])
	raw = bytes.TrimPrefix(raw, []byte("("))
	var state map[string]any
	if json.NewDecoder(bytes.NewReader(raw)).Decode(&state) != nil {
		return nil
	}
	listing := rentalPath(state, "listing", "entity")
	if spotahomeString(listing["id"]) != strings.TrimPrefix(RentalListingKey(ref), "ut") {
		return fmt.Errorf("HousingAnywhere terms identify another listing")
	}
	rentalCopyTerms(facts, listing, "currency", "minimumStayMonths", "maximumStay", "contractType", "rentalPeriodType", "preferredGender", "minAge", "maxAge", "couplesAllowed", "facilities", "utilities", "depositPolicy", "cancellationPolicy", "bookablePeriods", "exclusions")
	facts["pricing_schedule"] = map[string]any{"type": listing["pricingType"], "values": listing["pricingValues"], "discounts": listing["pricingDiscountValues"], "currency": listing["currency"], "amount_unit": "minor_currency_unit"}
	facts["costs"] = map[string]any{"items": listing["costs"], "currency": listing["currency"], "amount_unit": "minor_currency_unit"}
	// freePlaces is the listing's capacity, not the building's bedroom count.
	rentalCapacity(facts, int(rentalNumber(listing["freePlaces"])), opts)
	rentalLeaseLength(facts, opts, 0, 0, int(rentalNumber(listing["minimumStayMonths"])), int(rentalNumber(listing["maximumStay"])))
	rentalPublishedCalendar(facts, listing["bookablePeriods"], "from", "to", rentalInclusiveOptions(opts))
	if opts.CheckIn != "" {
		if exclusions, ok := listing["exclusions"].([]any); ok {
			for _, raw := range exclusions {
				e := rentalMap(raw)
				from, to := rentalCalendarDate(e["from"]), rentalCalendarDate(e["to"])
				if from != "" && to != "" && from < opts.CheckOut && to >= opts.CheckIn {
					facts["calendar_matches_request"] = false
					rentalUnavailable(facts, "The requested period intersects a published exclusion.")
				}
			}
		}
	}
	return nil
}

func rentalUniplacesTerms(facts map[string]any, ref models.SourceRef, body []byte, opts RentalDetailOptions) error {
	page := rentalScript(body, "__NEXT_DATA__")
	offer := rentalPath(page, "props", "pageProps", "initialState", "offer", "offerAggregate", "accommodation_offer")
	if offer == nil {
		return nil
	}
	if spotahomeString(offer["id"]) != RentalListingKey(ref) {
		return fmt.Errorf("Uniplaces terms identify another offer")
	}
	rentalCopyTerms(facts, offer, "requisites", "restrictions", "contract", "costs")
	rentalMap(facts["lease_terms"])["amount_unit"] = "minor_currency_unit"
	facts["source_amount_unit"] = "minor_currency_unit"
	conditions := rentalPath(offer, "requisites", "conditions")
	rentalCapacity(facts, int(rentalNumber(conditions["max_guests"])), opts)
	rentalLeaseLength(facts, opts, int(rentalNumber(conditions["minimum_nights"])), 0, 0, 0)
	availability := rentalPath(offer, "availabilities")
	facts["availability_rules"] = availability["availability_rules"]
	rentalPublishedCalendar(facts, rentalPath(availability, "standard_unitary")["available_periods"], "start_date", "end_date", rentalInclusiveOptions(opts))
	return nil
}

func rentalWunderflatsTerms(facts map[string]any, ref models.SourceRef, body []byte, opts RentalDetailOptions) error {
	page := rentalScript(body, "data-hydrant")
	listing := rentalPath(page, "pageData", "listing")
	if listing == nil {
		return nil
	}
	if facts["listing_scope"] != "group" && rentalText(listing["_id"]) != RentalListingKey(ref) {
		return fmt.Errorf("Wunderflats terms identify another listing")
	}
	rentalCopyTerms(facts, listing, "minBookingDuration", "maxBookingDuration", "rentalOption", "restrictions", "petRules", "smokingRules", "houseRulesText", "services", "pricing", "price", "currency", "deposit", "fee", "sftValue", "finalCleaningFee", "isUnlimited")
	rentalMap(facts["lease_terms"])["amount_unit"] = "minor_currency_unit"
	facts["source_amount_unit"] = "minor_currency_unit"
	if deposit, ok := rentalMinorAmount(listing["deposit"]); ok && facts["listing_scope"] != "group" && listing["partOfGroup"] != true && bluegroundCurrencyRe.MatchString(rentalText(listing["currency"])) {
		facts["security_deposit"] = rentalMinorDeposit(deposit, rentalText(listing["currency"]), true)
	}
	// A group only proves membership. Its rates/capacity cannot establish the
	// selected unit's availability, even when a stale availableFrom exists.
	if facts["listing_scope"] != "group" {
		rentalCapacity(facts, int(rentalNumber(listing["accommodates"])), opts)
		rentalLeaseLength(facts, opts, 0, 0, int(rentalNumber(listing["minBookingDuration"])), int(rentalNumber(listing["maxBookingDuration"])))
	}
	return nil
}

func rentalSpotahomeTerms(facts map[string]any, ref models.SourceRef, body []byte, opts RentalDetailOptions) error {
	marker := []byte("window.__reactRouterContext.streamController.enqueue(")
	i := bytes.Index(body, marker)
	if i < 0 {
		return nil
	}
	var raw string
	if json.NewDecoder(bytes.NewReader(body[i+len(marker):])).Decode(&raw) != nil {
		return nil
	}
	decoder, err := newSpotahomeDecoder([]byte(strings.TrimSpace(raw)))
	if err != nil {
		return nil
	}
	listing := rentalPath(decoder.resolve(0), "loaderData", "marketplace-show-rentable-unit", "listing")
	if spotahomeString(listing["id"]) != RentalListingKey(ref) {
		return fmt.Errorf("Spotahome terms identify another listing")
	}
	rentalCopyTerms(facts, listing, "cityId", "minStay", "maxStay", "stayRules", "bookingConditions", "contractType", "landlordRules", "billsState", "restrictions", "suitability", "propertyFeatures", "cancellationPolicy")
	facts["pricing_schedule"] = listing["pricing"]
	rentalLeaseLength(facts, opts, int(rentalNumber(listing["minStay"])), int(rentalNumber(listing["maxStay"])), 0, 0)
	rentalPublishedCalendar(facts, listing["availabilities"], "from", "to", opts)
	// Published schema occupancy can reject an oversized party; suitability
	// (couples, student status, employment) remains a separate restriction.
	if occupancy := rentalMap(facts["occupancy"]); occupancy != nil {
		rentalCapacity(facts, int(rentalNumber(occupancy["maxValue"])), opts)
	}
	return nil
}
