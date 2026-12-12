package mcp

import (
	"fmt"
	"slices"
	"strings"
)

// The Google Hotels brand filter describes families, including properties
// whose public name omits the parent chain. Keep brand's substring semantics.
const gHotelsBrandFamilies = "IHG, BEST_WESTERN, CHOICE, HILTON, ACCOR, HYATT, MARRIOTT, WYNDHAM, FOUR_SEASONS"

func parseGHotelsBrands(args map[string]any) ([]string, error) {
	if _, exists := args["brands"]; !exists {
		return nil, nil
	}
	raw := argStringSlice(args, "brands")
	switch v := args["brands"].(type) {
	case []string:
		raw = v
	case []any:
		if len(raw) != len(v) {
			return nil, fmt.Errorf("brands must contain only strings")
		}
	case string:
		if len(raw) == 0 {
			return nil, fmt.Errorf("brands must name at least one brand family")
		}
	default:
		return nil, fmt.Errorf("brands must be a list of brand families")
	}
	valid := strings.Split(gHotelsBrandFamilies, ", ")
	var brands []string
	for _, value := range raw {
		key := strings.ToUpper(strings.Join(strings.Fields(strings.ReplaceAll(value, "-", " ")), "_"))
		if !slices.Contains(valid, key) {
			return nil, fmt.Errorf("unknown Google Hotels brand %q (choose %s)", value, gHotelsBrandFamilies)
		}
		if !slices.Contains(brands, key) {
			brands = append(brands, key)
		}
	}
	// Set order must not change the shared search key.
	slices.Sort(brands)
	return brands, nil
}
