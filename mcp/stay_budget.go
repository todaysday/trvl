package mcp

import (
	"context"
	"fmt"
	"github.com/MikkoParkkola/trvl/internal/destinations"
	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
	"math"
	"strings"

	"golang.org/x/text/currency"
)

func stayBudgetTool(name string) bool {
	return name == "search_hotels" || name == "search_accommodations"
}

func validateStayBudget(args map[string]any) error {
	low, high := argFloat(args, "min_price", math.NaN()), argFloat(args, "max_price", math.NaN())
	if !(low >= 0) || math.IsInf(low, 0) {
		return fmt.Errorf("min_price is required and must be a finite non-negative nightly price")
	}
	if !(high > 0) || math.IsInf(high, 0) || high < low {
		return fmt.Errorf("max_price must be a positive finite nightly price at least min_price")
	}
	if _, present := args["currency"]; present {
		unit, err := currency.ParseISO(strings.TrimSpace(argString(args, "currency")))
		if err != nil || unit == currency.XXX {
			return fmt.Errorf("currency must be a valid ISO 4217 code")
		}
	}
	return nil
}

// Compare the whole stay before rounding a displayed nightly average.
func stayOfferBudget(ctx context.Context, o models.AccommodationOffer, opts hotels.HotelSearchOptions) string {
	if !opts.SeparateUnverified {
		return ""
	}
	nights := float64(stayNights(opts.CheckIn, opts.CheckOut))
	if nights <= 0 {
		return "unknown_basis"
	}
	total := o.TotalPrice
	if total <= 0 {
		total = o.NightlyPrice * nights
	}
	if total <= 0 {
		if o.LeadInPrice > 0 {
			return "unknown_basis"
		}
		return "missing_price"
	}
	if o.Currency == "" {
		return "currency_mismatch"
	}
	value, code := destinations.ConvertCurrency(ctx, total, strings.ToUpper(o.Currency), opts.Currency)
	if code != opts.Currency {
		return "currency_mismatch"
	}
	if value < opts.MinPrice*nights || value > opts.MaxPrice*nights {
		return "outside"
	}
	if o.ChargeStatus.Approximate {
		return "incomplete_quote"
	}
	return ""
}
