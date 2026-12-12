package mcp

import (
	"slices"
	"strings"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
)

// A catalogue entry alone never confirms availability. Only priced leases
// requiring a later checkout also carry a full-month comparison.
type monthlyAlternative struct {
	Cost                *rentalCost               `json:"cost,omitempty"`
	BudgetStatus        string                    `json:"budget_status,omitempty"`
	fullRent            float64                   // budget currency, only when one month's rent covers the period
	Name                string                    `json:"name"`
	HotelID             string                    `json:"hotel_id,omitempty"`
	HeadlineProvider    string                    `json:"headline_provider,omitempty"`
	Address             string                    `json:"address,omitempty"`
	PropertyType        string                    `json:"property_type,omitempty"`
	BookingURL          string                    `json:"booking_url,omitempty"`
	SourceRefs          []models.SourceRef        `json:"source_refs,omitempty"`
	PriceScope          string                    `json:"price_scope,omitempty"`
	MonthlyBilling      string                    `json:"monthly_billing,omitempty"`
	MinStayNights       int                       `json:"min_stay_nights,omitempty"`
	MinStayMonths       int                       `json:"min_stay_months,omitempty"`
	PriceBasis          string                    `json:"price_basis"`
	Price               float64                   `json:"price,omitempty"`
	Currency            string                    `json:"currency,omitempty"`
	PriceUnavailable    bool                      `json:"price_unavailable,omitempty"`
	ComparablePrice     float64                   `json:"comparable_price,omitempty"`
	ComparableCurrency  string                    `json:"comparable_currency,omitempty"`
	MonthlyOption       *models.MonthlyRentOption `json:"monthly_option,omitempty"`
	UnverifiedAmenities []string                  `json:"unverified_amenities,omitempty"`
	PriceWarnings       []string                  `json:"price_warnings,omitempty"`
}

func isMonthlyRental(h models.HotelResult) bool {
	return h.PriceBasis == models.PriceBasisMonthly || h.MonthlyOption != nil
}

// ComparablePrice is the headline in the search target currency. Use it
// only when it represents the same full rent as the displayed comparison.
// PerNightKey may include proration or rounding and is never a stay total.
func comparableMonthlyRent(h models.HotelResult, target string) float64 {
	if h.PriceBasis != models.PriceBasisMonthly || h.Price <= 0 || h.Currency == "" || target == "" {
		return 0
	}
	if opt := h.MonthlyOption; opt != nil && (opt.ComparisonTotal != h.Price || !strings.EqualFold(opt.Currency, h.Currency)) {
		return 0
	}
	if strings.EqualFold(h.Currency, target) {
		return h.Price
	}
	if slices.Contains(h.PriceWarnings, models.PriceWarningCurrencyNotConverted) {
		return 0
	}
	return h.ComparablePrice
}

// Keep the order set by discovery. Monthly comparisons have their own
// display limit and never spend the room verification budget.
func separateMonthlyAlternatives(rows []models.HotelResult, need models.AccommodationNeed, targetCurrency string, limit int) (exact []models.HotelResult, alternatives []monthlyAlternative, omitted int) {
	first := slices.IndexFunc(rows, isMonthlyRental)
	if first < 0 {
		return rows, nil, 0
	}
	monthEnd := hotels.MonthlyRentalCheckOut(need.CheckIn)
	exact = append(make([]models.HotelResult, 0, len(rows)), rows[:first]...)
	for _, h := range rows[first:] {
		if !isMonthlyRental(h) {
			exact = append(exact, h)
			continue
		}
		if need.MinStars > 0 && h.Stars > 0 && h.Stars < need.MinStars {
			continue
		}
		converted := comparableMonthlyRent(h, targetCurrency)
		var rent float64
		// A single rent cannot establish the total of a longer stay.
		if h.MonthlyOption != nil || monthEnd != "" && need.CheckOut == monthEnd {
			if need.Currency != "" && strings.EqualFold(need.Currency, targetCurrency) {
				rent = converted
			} else if need.Currency == "" || strings.EqualFold(need.Currency, h.Currency) {
				rent = comparableMonthlyRent(h, h.Currency)
			}
		}
		if need.MaxTotalPrice > 0 && (rent <= 0 || rent > need.MaxTotalPrice) {
			continue
		}
		if len(alternatives) >= limit {
			omitted++
			continue
		}
		alt := monthlyAlternative{
			fullRent: rent,
			Name:     h.Name, HotelID: h.HotelID, HeadlineProvider: h.HeadlineProvider, BookingURL: h.BookingURL,
			SourceRefs: h.SourceRefs, PriceBasis: h.PriceBasis, MonthlyOption: h.MonthlyOption, PropertyType: h.PropertyType, Address: h.Address,
			Price: h.Price, Currency: h.Currency, PriceUnavailable: h.Price <= 0,
			PriceScope: h.PriceScope, MonthlyBilling: h.MonthlyBilling, MinStayNights: h.MinStayNights, MinStayMonths: h.MinStayMonths,
			UnverifiedAmenities: h.UnverifiedAmenities, PriceWarnings: h.PriceWarnings,
		}
		if need.MaxTotalPrice > 0 {
			alt.BudgetStatus = "provisional"
		}
		if converted > 0 && !strings.EqualFold(h.Currency, targetCurrency) {
			alt.ComparablePrice, alt.ComparableCurrency = converted, targetCurrency
		}
		alternatives = append(alternatives, alt)
	}
	return exact, alternatives, omitted
}

func monthlyOptionSchema() map[string]any {
	return map[string]any{
		"type":        "object",
		"description": "A full calendar month with a later checkout. Verify occupancy, availability, fees and contract terms separately.",
		"properties": map[string]any{
			"rental_check_out":        schemaStringDesc("Proposed checkout for a month starting at the requested check-in."),
			"rental_nights":           schemaIntDesc("Nights covered by that month."),
			"requested_nights":        schemaIntDesc("Nights the traveller originally requested."),
			"comparison_total":        schemaNumDesc("Full monthly rent for comparison, excluding any unconfirmed extra charges."),
			"effective_nightly_price": schemaNumDesc("Full rent divided by requested nights for comparison only."),
			"currency":                schemaString(),
		},
	}
}

func monthlyAlternativeSchema() map[string]any {
	return map[string]any{"type": "object", "properties": map[string]any{
		"name": schemaString(), "hotel_id": schemaString(), "headline_provider": schemaString(),
		"property_type": schemaString(), "address": schemaString(),
		"booking_url": schemaString(), "source_refs": schemaArray(sourceReferenceSchema()),
		"price_basis": schemaString(), "monthly_option": monthlyOptionSchema(),
		"price": schemaNumDesc("Advertised rent for one month, excluding unconfirmed fees."), "currency": schemaString(),
		"price_unavailable":   schemaBoolDesc("No monthly price was published."),
		"cost":                rentalCostSchema(),
		"budget_status":       schemaStringDesc("confirmed for a full verified amount within budget, provisional when only known costs or the advertised rent fit."),
		"comparable_price":    schemaNumDesc("Equivalent of the full monthly rent in the search currency, when converted."),
		"comparable_currency": schemaString(),
		"price_scope":         schemaString(), "monthly_billing": schemaString(),
		"min_stay_nights": schemaInt(), "min_stay_months": schemaInt(),
		"unverified_amenities": schemaStringArray(), "price_warnings": schemaStringArray(),
	}}
}
