package mcp

import "time"

// Monthly alternatives can rent a full month for a shorter requested trip.
// Carry the actual lease dates in the visible row and the disk snapshot so
// cached and stateless details make the same property request.
func attachMonthlyDetailParams(body, params map[string]any) {
	for _, section := range []string{"hotels", "candidates", "monthly_alternatives"} {
		rows, _ := body[section].([]any)
		for _, raw := range rows {
			row, _ := raw.(map[string]any)
			option, _ := row["monthly_option"].(map[string]any)
			end := argString(option, "rental_check_out")
			start := argString(params, "check_in")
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
			actual["check_out"] = end
			row["detail_params"] = actual
		}
	}
}
