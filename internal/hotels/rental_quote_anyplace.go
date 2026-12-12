package hotels

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

// Read-only queries published by Anyplace's RoomPage and RentCalculator
// clients. Neither request uses an API token, login, credits, or a mutation.
const anyplaceDetailQuery = `query RoomPage($citySlug:String!,$propertySlug:String!,$moveInDate:ISO8601Date,$moveOutDate:ISO8601Date){
 propertyInfo(citySlug:$citySlug,slug:$propertySlug){
 id slug name address description latitude longitude minimumStay maximumStay petsAllowed addtionalRules
 city{slug} currency{code} cancellationPolicy{name shortDescription longDescription}
 photos{url caption} hotelAmenities{amenity{name keyword description}}
 reviews{comments firstName ratingValue reviewedAt} hotelsMetadataReviews{author content rating reviewedAt}
 rooms{id name available(moveInDate:$moveInDate,moveOutDate:$moveOutDate) occupancyLimit nextAvailableDate
 numberOfBedrooms numberOfBathrooms numberOfBeds bedsDescription spaceInSqFeet
 photos{url caption} basePrice{baseMonthlyRate baseNightlyRate currency} basePriceWithCharges
 roomAmenities{amenity{name keyword description}} roomPetCharge{amount deposit depositRefundable description numberOfPetsAllowed}
 roomParkingCharge{amount description numberOfParking subjectToAvailability}}
 }}`

const anyplaceQuoteQuery = `query RentCalculator($rentCalculatorAttrs:RentCalculatorInput!){
 rentCalculator(rentCalculatorAttrs:$rentCalculatorAttrs){
 totalDurationPrice{amount currency} isPayInFull
 scheduledRents{date numberOfNights displayCurrency{currency rent}}
 initialPayment{displayCurrency{currency deposit monthlyAmount totalAmount totalTaxAmount
 petFee{amount deposit depositRefundable} roomCharges{amount frequency title type}
 taxes{taxAmount title type value}} propertyCurrency{currency}}
 payInFull{displayCurrency{currency deposit totalAmount totalTaxAmount
 petFee{amount deposit depositRefundable} roomCharges{amount title} taxes{taxAmount title type value}}}
 }}`

func rentalAnyplaceDetails(ctx context.Context, ref models.SourceRef, opts RentalDetailOptions, requestedOut string) (map[string]any, error) {
	u, _ := url.Parse(ref.URL)
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) != 3 || parts[0] != "listings" {
		return nil, fmt.Errorf("Anyplace dated lookup requires the original city-scoped listing URL")
	}
	variables := map[string]any{"citySlug": parts[1], "propertySlug": parts[2]}
	if opts.CheckIn != "" {
		variables["moveInDate"], variables["moveOutDate"] = opts.CheckIn, opts.CheckOut
	}
	data, err := rentalAnyplaceGraphQL(ctx, ref, anyplaceDetailQuery, variables)
	if err != nil {
		return nil, err
	}
	property := rentalPath(data, "propertyInfo")
	if rentalText(property["slug"]) != parts[2] || rentalText(rentalPath(property, "city")["slug"]) != parts[1] ||
		ref.ID != "" && rentalText(property["id"]) != ref.ID {
		return nil, fmt.Errorf("Anyplace returned a different property")
	}
	facts := map[string]any{"listing": property}
	for _, key := range []string{"name", "address", "description", "latitude", "longitude", "reviews", "hotelsMetadataReviews", "cancellationPolicy", "hotelAmenities"} {
		if value := property[key]; value != nil {
			facts[key] = value
		}
	}
	m := rentalMetadata{ref: ref, facts: facts, seen: map[string]bool{}}
	m.image(property["photos"])
	rooms, _ := property["rooms"].([]any)
	for _, raw := range rooms {
		m.image(rentalMap(raw)["photos"])
	}
	facts["photos"] = m.photos
	rentalRequestedStay(facts, opts, requestedOut)
	rentalCopyTerms(facts, property, "minimumStay", "maximumStay", "petsAllowed", "addtionalRules", "cancellationPolicy")
	if opts.CheckIn == "" || opts.Rooms > 1 {
		return facts, nil
	}
	if !rentalLeaseLength(facts, opts, int(rentalNumber(property["minimumStay"])), int(rentalNumber(property["maximumStay"])), 0, 0) {
		return facts, nil
	}
	if pets, ok := property["petsAllowed"].(bool); ok && !pets && opts.Pets > 0 {
		rentalUnavailable(facts, "The property's published rules do not allow pets.")
		return facts, nil
	}
	// A reference emitted by search identifies the property. Do not silently
	// replace its selected room with a different room when the property has
	// several room types; their current facts are all returned above.
	if len(rooms) != 1 {
		facts["quote_notice"] = "The property has several room types; its room-level availability is returned, but no single room total is selected."
		return facts, nil
	}
	room := rentalMap(rooms[0])
	if !rentalCapacity(facts, int(rentalNumber(room["occupancyLimit"])), opts) {
		facts["quote_status"] = "unavailable"
		return facts, nil
	}
	available, ok := room["available"].(bool)
	if !ok || rentalText(room["id"]) == "" {
		facts["quote_error"] = "Anyplace supplied no dated room availability or identity."
		facts["quote_status"] = "error"
		return facts, nil
	}
	facts["availability_checked"], facts["available"] = true, available
	if !available {
		rentalUnavailable(facts, "Anyplace reports that this room is unavailable for the requested dates.")
		return facts, nil
	}
	data, err = rentalAnyplaceGraphQL(ctx, ref, anyplaceQuoteQuery, map[string]any{"rentCalculatorAttrs": map[string]any{
		"displayCurrency": sources.RequestUSD, "roomId": room["id"], "numberOfGuests": opts.guests(),
		"moveInDate": opts.CheckIn, "moveOutDate": opts.CheckOut, "useUserCredits": false, "numberOfPets": opts.Pets,
	}})
	if err == nil {
		err = applyAnyplaceQuote(facts, rentalPath(data, "rentCalculator"), opts)
	}
	if err != nil {
		facts["quote_status"], facts["quote_error"] = "error", err.Error()
	}
	return facts, nil
}

func applyAnyplaceQuote(facts, quote map[string]any, opts RentalDetailOptions) error {
	// RentCalculator returns a payment schedule rather than echoing dates.
	// Require its first date and complete night count to match this request.
	ci, _ := time.Parse(time.DateOnly, opts.CheckIn)
	co, _ := time.Parse(time.DateOnly, opts.CheckOut)
	nights := int(co.Sub(ci).Hours() / 24)
	schedule, _ := quote["scheduledRents"].([]any)
	count, next := 0, ci
	for _, raw := range schedule {
		period := rentalMap(raw)
		days := rentalNumber(period["numberOfNights"])
		if days <= 0 || days > float64(nights) || days != math.Trunc(days) || rentalText(period["date"]) != next.Format(time.DateOnly) {
			return fmt.Errorf("Anyplace supplied an incomplete payment period")
		}
		count += int(days)
		next = next.AddDate(0, 0, int(days))
	}
	if len(schedule) == 0 || rentalText(rentalMap(schedule[0])["date"]) != opts.CheckIn || count != nights {
		return fmt.Errorf("Anyplace payment schedule did not confirm the requested period")
	}
	total := rentalPath(quote, "totalDurationPrice")
	// The source UI labels displayCurrency.deposit "Refundable Security
	// Deposit" and the payment total "Incl. Deposit". Preserve the booking
	// total and establish its relation to these payments before subtracting.
	part := rentalPath(quote, "initialPayment", "displayCurrency")
	full, paymentModeKnown := quote["isPayInFull"].(bool)
	if full {
		part = rentalPath(quote, "payInFull", "displayCurrency")
	}
	if rentalText(part["currency"]) != rentalText(total["currency"]) {
		return fmt.Errorf("Anyplace returned inconsistent quote currencies")
	}
	deposit, known := part["deposit"].(float64)
	if !known || deposit < 0 || math.IsInf(deposit, 0) || math.IsNaN(deposit) {
		return fmt.Errorf("Anyplace supplied no valid security deposit")
	}
	facts["dated_quote"] = quote
	facts["security_deposit"] = map[string]any{"amount": deposit, "currency": total["currency"], "refundable": true}
	bookingTotal, currency := rentalNumber(total["amount"]), rentalText(total["currency"])
	refundable, knownRefundability := deposit, true
	if pet := rentalMap(part["petFee"]); pet != nil {
		facts["pet_charge"] = pet
		petDeposit := rentalNumber(pet["deposit"])
		if petDeposit < 0 || math.IsNaN(petDeposit) || math.IsInf(petDeposit, 0) {
			return fmt.Errorf("Anyplace supplied an invalid pet deposit")
		}
		if petDeposit > 0 {
			returns, known := pet["depositRefundable"].(bool)
			knownRefundability = known
			if known && returns {
				refundable += petDeposit
			}
		}
	}
	firstPayment, hasFirstPayment := part["totalAmount"].(float64)
	hasFirstPayment = hasFirstPayment && firstPayment >= 0 && !math.IsInf(firstPayment, 0)
	included := full && hasFirstPayment && math.Abs(firstPayment-bookingTotal) < .005
	if !full {
		sum, valid := 0.0, true
		for _, raw := range schedule {
			payment := rentalPath(raw, "displayCurrency")
			amount, ok := payment["rent"].(float64)
			valid = valid && ok && amount >= 0 && rentalText(payment["currency"]) == currency
			sum += amount
		}
		first := rentalPath(schedule[0], "displayCurrency")
		included = valid && hasFirstPayment && math.Abs(sum-bookingTotal) < .005 && math.Abs(rentalNumber(first["rent"])-firstPayment) < .005
	}
	if !knownRefundability || refundable > 0 && !included {
		facts["quote_status"] = "partial"
		facts["stay_price_verified"] = false
		facts["stay_quote"] = map[string]any{"check_in": opts.CheckIn, "check_out": opts.CheckOut, "nights": nights, "booking_total": bookingTotal, "currency": currency,
			"price_note": "The source booking total is available, but refundable deposit coverage could not be established. No comparable rent total or nightly price is derived."}
		return nil
	}
	if !rentalSetTotal(facts, opts, bookingTotal-refundable, currency) {
		return fmt.Errorf("Anyplace supplied no positive non-refundable stay cost")
	}
	stay := facts["stay_quote"].(map[string]any)
	if paymentModeKnown && included {
		stay["upfront_payment"] = firstPayment
	}
	stay["booking_total"], stay["refundable_deposit_total"] = bookingTotal, refundable
	stay["fees_included"], stay["taxes_included"], stay["refundable_deposits_included"] = true, true, false
	stay["occupancy_verified"], stay["pets_verified"] = facts["room_occupancy_verified"], true
	stay["party_pricing_verified"] = true
	stay["price_components"], stay["taxes"] = part["roomCharges"], part["taxes"]
	stay["price_note"] = "The comparable stay total excludes confirmed refundable deposits from the source booking_total. Quoted fees, taxes and non-refundable pet charges remain included. No member credits or optional parking/cleaning were selected."
	return nil
}

func rentalAnyplaceGraphQL(ctx context.Context, ref models.SourceRef, query string, variables map[string]any) (map[string]any, error) {
	return rentalGraphQL(ctx, ref, "/api/graphql", query, variables)
}
