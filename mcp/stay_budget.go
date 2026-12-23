package mcp

import (
	"fmt"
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
