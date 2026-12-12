package hotels

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
	"golang.org/x/net/html"
)

var flatioAvailabilityRe = regexp.MustCompile(`(?s)<script\b[^>]*\bid=["']offerAvailabilityData["'][^>]*>(.*?)</script>`)

type flatioCalendarDay struct {
	Available, MoveIn, CheckoutOnly bool
	IsGap                           bool
	FreeDays                        int
}

// The property route uses from/to, unlike the city's f[from]/f[to]. Its
// JSON-LD offer contains the full total and service fee for those exact dates.
func rentalFlatioQuote(facts map[string]any, ref models.SourceRef, body []byte, opts RentalDetailOptions) error {
	var from, to string
	z := html.NewTokenizer(bytes.NewReader(body))
	var offers []map[string]any
	for token := z.Next(); token != html.ErrorToken; token = z.Next() {
		if token != html.StartTagToken && token != html.SelfClosingTagToken {
			continue
		}
		tag := z.Token()
		attrs := map[string]string{}
		for _, a := range tag.Attr {
			attrs[a.Key] = a.Val
		}
		if tag.Data == "input" {
			switch attrs["id"] {
			case "dateFromInput":
				from = attrs["value"]
			case "dateToInput":
				to = attrs["value"]
			}
		}
		if tag.Data == "script" && attrs["type"] == "application/ld+json" && z.Next() == html.TextToken {
			var graph map[string]any
			if json.Unmarshal(z.Text(), &graph) == nil {
				for _, node := range rentalPropertyNodes(graph) {
					m := rentalMetadata{ref: ref}
					if !m.sameListing(rentalText(node["url"])) {
						continue
					}
					if occupancy, ok := node["occupancy"].(map[string]any); ok {
						rentalCapacity(facts, int(rentalNumber(occupancy["maxValue"])), opts)
					}
					if offer, ok := node["offers"].(map[string]any); ok {
						offers = append(offers, offer)
					}
				}
			}
		}
	}
	if from != opts.CheckIn || to != opts.CheckOut {
		return fmt.Errorf("Flatio did not retain the requested dates")
	}
	if len(offers) != 1 {
		return fmt.Errorf("Flatio supplied no unambiguous property offer")
	}
	offer := offers[0]
	u, err := url.Parse(rentalText(offer["url"]))
	if err != nil || u.Query().Get("from") != from || u.Query().Get("to") != to {
		return fmt.Errorf("Flatio offer did not identify its quoted dates")
	}
	u.RawQuery = ""
	matched := ref
	matched.URL = u.String()
	if RentalListingKey(matched) != RentalListingKey(ref) {
		return fmt.Errorf("Flatio supplied a quote for another property")
	}
	var calendar struct {
		AvailabilityCalendar     map[string]flatioCalendarDay
		MinRentDays, MaxRentDays int
		MinRentDaysGap           *int
	}
	if match := flatioAvailabilityRe.FindSubmatch(body); match != nil && json.Unmarshal(match[1], &calendar) == nil {
		ci, _ := time.Parse(time.DateOnly, from)
		co, _ := time.Parse(time.DateOnly, to)
		complete, available := true, true
		for day := ci; !day.After(co); day = day.AddDate(0, 0, 1) {
			entry, known := calendar.AvailabilityCalendar[day.Format(time.DateOnly)]
			if !known {
				complete = false
				break
			}
			if day.Equal(ci) && !entry.MoveIn || day.Before(co) && !entry.Available || day.Equal(co) && !entry.Available && !entry.CheckoutOnly {
				available = false
			}
		}
		if complete {
			facts["availability_checked"] = true
			facts["available"] = available
			if !available {
				facts["unavailable_reason"] = "The property calendar does not allow the complete requested period."
			}
		}
		// The site's public datepicker (main-DBTlOhza.js) counts both ends:
		// its range validator compares dayDifference + 1 with the minimum.
		// A smaller gap minimum applies only when the check-in is marked isGap.
		// maxRange uses the same inclusive date-range unit.
		minimum := calendar.MinRentDays
		possibleGapMinimum := 0
		if gap := calendar.MinRentDaysGap; gap != nil && *gap > 0 && *gap < minimum {
			start, known := calendar.AvailabilityCalendar[from]
			if known && start.IsGap {
				minimum = *gap
				facts["effective_minimum_rental_days"] = minimum
			} else if !known {
				possibleGapMinimum = *gap
			}
		}
		if calendar.MinRentDays > 0 {
			facts["minimum_rental_days"] = calendar.MinRentDays
		}
		if calendar.MaxRentDays > 0 {
			facts["maximum_rental_days"] = calendar.MaxRentDays
		}
		if minimum > 0 || calendar.MaxRentDays > 0 {
			days := int(co.Sub(ci).Hours()/24) + 1
			tooShort := minimum > 0 && days < minimum
			tooLong := calendar.MaxRentDays > 0 && days > calendar.MaxRentDays
			// A missing check-in day cannot rule out the published gap
			// exception. Length is unknown only between the two minima;
			// falling below both or exceeding the maximum still rules it out.
			unknownMinimum := possibleGapMinimum > 0 && days >= possibleGapMinimum && tooShort
			facts["rental_day_count_basis"] = "inclusive_calendar_days"
			if !unknownMinimum || tooLong {
				allowed := !tooShort && !tooLong
				facts["lease_length_matches_request"] = allowed
				if !allowed {
					rentalUnavailable(facts, "The requested period does not satisfy the property's published rental length.")
				}
			}
		}
	}
	if rentalText(offer["availability"]) != "https://schema.org/InStock" {
		facts["available"] = false
		facts["availability_checked"] = true
	}
	if matches, ok := facts["occupancy_matches_request"].(bool); ok && !matches {
		facts["available"] = false
	}
	if available, ok := facts["available"].(bool); ok && !available {
		facts["quote_status"] = "unavailable"
		return nil
	}
	currency := rentalText(offer["priceCurrency"])
	specs, _ := offer["priceSpecification"].([]any)
	var total float64
	var components []any
	for _, raw := range specs {
		sp, _ := raw.(map[string]any)
		name := strings.ToLower(rentalText(sp["name"]))
		if rentalText(sp["@type"]) == "CompoundPriceSpecification" && (name == "in total" || name == "total") && rentalText(sp["priceCurrency"]) == currency {
			if total != 0 {
				return fmt.Errorf("Flatio supplied several full-stay totals")
			}
			total = rentalNumber(sp["price"])
			components, _ = sp["priceComponent"].([]any)
		}
	}
	if !rentalSetTotal(facts, opts, total, currency) {
		return fmt.Errorf("Flatio supplied no explicit full-stay total")
	}
	stay := facts["stay_quote"].(map[string]any)
	stay["price_components"] = components
	// Only copy an explicitly identified full-stay rent. A standalone
	// monthly or nightly price is not part of this dated breakdown.
	var rent float64
	for _, raw := range components {
		item := rentalMap(raw)
		if strings.EqualFold(rentalText(item["name"]), "Rent per stay") {
			if rent != 0 || item["priceCurrency"] != nil && item["priceCurrency"] != currency {
				rent = 0
				break
			}
			rent = rentalNumber(item["price"])
		}
	}
	if rent > 0 && rent <= total {
		stay["source_rent_total"] = rent
	}
	stay["occupancy_verified"] = facts["room_occupancy_verified"]
	stay["price_note"] = "The property's dated total includes the rent and service fee listed below. Capacity is checked separately; additional guest, pet or local tax charges are not independently verified."
	// Return the refundable security deposit separately; it is not rent.
	if terms, ok := offer["additionalProperty"].([]any); ok {
		for _, raw := range terms {
			term, _ := raw.(map[string]any)
			if rentalText(term["propertyID"]) == "securityDeposit" {
				facts["security_deposit"] = map[string]any{"amount": term["value"], "currency": term["unitText"]}
			}
		}
	}
	return nil
}

func rentalPropertyNodes(node map[string]any) []map[string]any {
	if rentalSchemaType(node["@type"]) {
		return []map[string]any{node}
	}
	var result []map[string]any
	if graph, ok := node["@graph"].([]any); ok {
		for _, raw := range graph {
			if child, ok := raw.(map[string]any); ok {
				result = append(result, rentalPropertyNodes(child)...)
			}
		}
	}
	if child, ok := node["mainEntity"].(map[string]any); ok {
		result = append(result, rentalPropertyNodes(child)...)
	}
	return result
}
