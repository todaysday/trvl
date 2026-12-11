package hotels

import (
	"context"
	"fmt"
	"net/url"

	"github.com/MikkoParkkola/trvl/internal/models"
)

// Landing documents these read-only, unauthenticated endpoints at
// /api/public/tools.json. The quote is the anonymous checkout schedule, not
// a reservation or an account-specific member price.
func rentalLandingDetails(ctx context.Context, ref models.SourceRef, opts RentalDetailOptions, requestedOut string) (map[string]any, error) {
	slug := RentalListingKey(ref)
	listing, err := rentalJSON(ctx, ref, "/api/public/homes/"+slug, nil)
	if err != nil {
		return nil, err
	}
	if rentalText(listing["slug"]) != slug {
		return nil, fmt.Errorf("Landing returned a different apartment")
	}
	facts := map[string]any{"listing": listing}
	for _, key := range []string{"name", "address", "bedrooms", "bathrooms", "square_feet", "minimum_nightly_stay", "available_from", "pet_policy", "laundry_type", "has_parking"} {
		if value := listing[key]; value != nil {
			facts[key] = value
		}
	}
	var photos []string
	if rows, ok := listing["photos"].([]any); ok {
		for _, row := range rows {
			photo, _ := row.(map[string]any)
			if raw := rentalText(photo["url"]); raw != "" {
				photos = append(photos, raw)
			}
		}
	}
	if len(photos) > 0 {
		facts["photos"] = photos
	}
	rentalRequestedStay(facts, opts, requestedOut)
	if opts.CheckIn == "" || opts.Rooms > 1 {
		return facts, nil
	}
	// The API has no people-count argument. Keep this independent from its
	// explicit availability result; beds never establish an occupancy limit.
	quote, err := rentalJSON(ctx, ref, "/api/public/homes/"+slug+"/quote", url.Values{
		"check_in": {opts.CheckIn}, "check_out": {opts.CheckOut},
	})
	if err == nil {
		err = applyLandingQuote(facts, slug, quote, opts)
	}
	if err != nil {
		facts["quote_status"] = "error"
		facts["quote_error"] = err.Error()
	}
	return facts, nil
}

func applyLandingQuote(facts map[string]any, slug string, quote map[string]any, opts RentalDetailOptions) error {
	if rentalText(quote["home_slug"]) != slug || rentalText(quote["start_date"]) != opts.CheckIn || rentalText(quote["end_date"]) != opts.CheckOut {
		return fmt.Errorf("Landing quote did not confirm the requested apartment and dates")
	}
	available, ok := quote["available"].(bool)
	if !ok {
		return fmt.Errorf("Landing quote did not state availability")
	}
	facts["availability_checked"], facts["available"] = true, available
	facts["quote_status"] = "unavailable"
	for _, key := range []string{"unavailable_reason", "unbookable_reason"} {
		if value := quote[key]; value != nil {
			facts[key] = value
		}
	}
	// Preserve the source breakdown, its coverage notice and booking links.
	// Both displayed prices and the billing schedule can be useful, but the
	// actual full-stay amount is charge_schedule.total_cost, never total_monthly.
	facts["dated_quote"] = quote
	if !available {
		return nil
	}
	schedule, _ := quote["charge_schedule"].(map[string]any)
	if !rentalSetTotal(facts, opts, rentalNumber(schedule["total_cost"]), rentalText(quote["currency"])) {
		return fmt.Errorf("Landing supplied no finite full-stay total")
	}
	stay := facts["stay_quote"].(map[string]any)
	stay["fees_included"] = true
	stay["price_note"] = quote["price_note"]
	// The API's explicit note excludes taxes; its amount is not a paid total.
	stay["taxes_included"] = false
	stay["occupancy_verified"] = false
	stay["pets_verified"] = opts.Pets == 0
	if opts.Pets > 0 {
		stay["pet_fee_notice"] = "The source prices cats and dogs separately. This quote excludes pets because their species was not supplied."
	}
	return nil
}
