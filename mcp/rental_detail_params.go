package mcp

import (
	"time"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
)

// Monthly alternatives can rent a full month for a shorter requested trip.
// Carry the actual lease dates in the visible row and the disk snapshot so
// cached and stateless details make the same property request.
func attachMonthlyDetailParams(body, params map[string]any) {
	for _, section := range []string{"hotels", "price_unverified", "candidates", "monthly_alternatives"} {
		rows, _ := body[section].([]any)
		for _, raw := range rows {
			row, _ := raw.(map[string]any)
			option, _ := row["monthly_option"].(map[string]any)
			end := argString(option, "rental_check_out")
			start := argString(params, "check_in")
			requested := argString(params, "check_out")
			// Unpriced monthly listings have no monthly_option but a later
			// checkout may still be needed for a mixed source such as Flatio.
			if end == "" && argString(row, "price_basis") == models.PriceBasisMonthly {
				end = hotels.MonthlyComparisonCheckOut(start, requested)
			}
			if _, err := time.Parse(time.DateOnly, end); err != nil || start == "" || end <= start {
				continue
			}
			// A row may already carry dates (for example a partial stay).
			// Preserve that provider-specific context instead of replacing it.
			if row["detail_params"] != nil {
				continue
			}
			actual := make(map[string]any, len(params))
			for key, value := range params {
				actual[key] = value
			}
			actual["check_out"], actual["rental_check_out"], actual["requested_check_out"] = end, end, requested
			row["detail_params"] = actual
		}
	}
}

// Reserve the per-row lease parameters before fitting discovery results.
// The shared search reserve covers party details and other metadata.
func monthlyReplySpace(data any) int {
	rows := 0
	switch v := data.(type) {
	case hotelSearchResponse:
		if v.HotelSearchResult != nil {
			for i := range v.Hotels {
				if v.Hotels[i].MonthlyOption != nil || v.Hotels[i].PriceBasis == models.PriceBasisMonthly && v.Hotels[i].Price <= 0 {
					rows++
				}
			}
		}
	case hotelDetailsSearchResponse:
		for i := range v.Hotels {
			if v.Hotels[i].MonthlyOption != nil || v.Hotels[i].PriceBasis == models.PriceBasisMonthly && v.Hotels[i].Price <= 0 {
				rows++
			}
		}
	case accommodationSearchResponse:
		for i := range v.MonthlyAlternatives {
			if v.MonthlyAlternatives[i].MonthlyOption != nil || v.MonthlyAlternatives[i].PriceUnavailable {
				rows++
			}
		}
	}
	return 180 * rows
}
