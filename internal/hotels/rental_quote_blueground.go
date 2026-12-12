package hotels

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

func rentalBluegroundQuote(ctx context.Context, facts map[string]any, ref models.SourceRef, body []byte, opts RentalDetailOptions) error {
	loc := bluegroundDetailRe.FindIndex(body)
	if loc == nil {
		return fmt.Errorf("Blueground supplied no property calendar")
	}
	var property struct {
		ID               int
		MaxGuestCount    *int
		BlockReservation bool
		BookingCalendar  struct {
			MinCheckIn, MaxCheckIn string
			Options                []struct {
				CheckIn, MinCheckOut, MaxCheckOut string
				MinStayNights, MinStayMonths      int
			}
		}
	}
	if err := json.NewDecoder(bytes.NewReader(body[loc[1]:])).Decode(&property); err != nil || property.ID <= 0 {
		return fmt.Errorf("Blueground supplied no usable property identity")
	}
	if property.MaxGuestCount != nil && !rentalCapacity(facts, *property.MaxGuestCount, opts) {
		facts["quote_status"] = "unavailable"
		return nil
	}
	if property.BlockReservation {
		facts["booking_requires_inquiry"] = true
	}
	calendar := property.BookingCalendar
	if len(calendar.Options) == 0 {
		return fmt.Errorf("Blueground supplied no check-in calendar")
	}
	available := false
	for _, option := range calendar.Options {
		if option.CheckIn != opts.CheckIn {
			continue
		}
		if _, err := time.Parse(time.DateOnly, option.MinCheckOut); err != nil {
			return fmt.Errorf("Blueground supplied an invalid minimum checkout")
		}
		if option.MaxCheckOut != "" {
			if _, err := time.Parse(time.DateOnly, option.MaxCheckOut); err != nil {
				return fmt.Errorf("Blueground supplied an invalid maximum checkout")
			}
		}
		available = opts.CheckOut >= option.MinCheckOut && (option.MaxCheckOut == "" || opts.CheckOut <= option.MaxCheckOut)
		facts["lease_constraints"] = map[string]any{
			"minimum_check_out": option.MinCheckOut, "maximum_check_out": option.MaxCheckOut,
			"minimum_nights": option.MinStayNights, "minimum_months": option.MinStayMonths,
		}
		break
	}
	facts["availability_checked"], facts["available"] = true, available
	if !available {
		facts["quote_status"] = "unavailable"
		facts["unavailable_reason"] = "The selected lease does not fit the property's check-in and checkout calendar."
		return nil
	}
	// This is the source's read-only listing-card rent breakdown. The property
	// ID comes from its verified page, not a converted or guessed listing ID.
	data, err := rentalJSON(ctx, ref, "/api/sp/property/"+strconv.Itoa(property.ID)+"/rent-breakdown", url.Values{
		"checkIn": {opts.CheckIn}, "checkOut": {opts.CheckOut}, "currency": {sources.RequestUSD},
	})
	if err != nil {
		return err
	}
	facts["rent_breakdown"] = data
	items, _ := data["lineItems"].([]any)
	var total, rent float64
	if len(items) == 0 {
		return fmt.Errorf("Blueground supplied no full-stay rent components")
	}
	for _, raw := range items {
		item, _ := raw.(map[string]any)
		// itemAmount and totalAmount are monthly. itemTotal covers the stay.
		value, ok := item["itemTotal"].(float64)
		if !ok || value < 0 || math.IsNaN(value) || math.IsInf(value, 0) {
			return fmt.Errorf("Blueground supplied an incomplete full-stay breakdown")
		}
		total += value
		if rentalText(item["itemName"]) == "RENT" {
			rent += value
		}
	}
	if !rentalSetTotal(facts, opts, total, rentalText(data["currency"])) {
		return fmt.Errorf("Blueground supplied no finite full-stay amount")
	}
	stay := facts["stay_quote"].(map[string]any)
	stay["price_components"] = items
	if rent > 0 {
		stay["source_rent_total"] = rent
	}
	stay["taxes_included"], stay["fees_included"] = false, false
	stay["occupancy_verified"] = facts["room_occupancy_verified"]
	stay["pets_verified"] = opts.Pets == 0
	stay["price_note"] = "The source breakdown covers rent and the recurring charges it lists. Taxes, one-time fees and refundable deposits require a checkout quote."
	return nil
}
