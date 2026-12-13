package mcp

import (
	"encoding/json"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
	"golang.org/x/text/currency"
)

// presentQuoteOutput runs on the detached JSON tree at the MCP boundary.
// Keep provider data, ranking, cached quotes and intermediate calculations
// at full precision. The assistant mirror may contain only the inner result
// of a routed call, or be a short pointer to structuredContent.
func presentQuoteOutput(tree any, blocks []ContentBlock) {
	if !normalizeQuoteFields(tree, "") {
		return
	}
	for i := range blocks {
		b := &blocks[i]
		if b.Annotations == nil || !slices.Contains(b.Annotations.Audience, "assistant") || !strings.HasPrefix(b.Text, "{") {
			continue
		}
		var mirror any
		dec := json.NewDecoder(strings.NewReader(b.Text))
		dec.UseNumber()
		if dec.Decode(&mirror) == nil && dec.InputOffset() == int64(len(b.Text)) && normalizeQuoteFields(mirror, "") {
			if raw, err := json.Marshal(mirror); err == nil {
				b.Text = string(raw)
			}
		}
	}
}

func normalizeQuoteFields(tree any, code string) bool {
	changed := false
	switch row := tree.(type) {
	case []any:
		for _, item := range row {
			changed = normalizeQuoteFields(item, code) || changed
		}
	case map[string]any:
		// Compact results can share the currency of the enclosing row.
		if c, ok := row["currency"].(string); ok {
			code = c
		}
		unavailable := row["price_provenance"] == string(models.PriceUnavailable) || row["price_unavailable"] == true
		for k, v := range row {
			switch k {
			case "params", "detail_params", "criteria", "need", "source_ref", "raw", "raw_response", "metadata", "input_schema", "output_schema":
				continue
			case "legs":
				if unavailable && hasKey(row, "total_duration") && hasKey(row, "total_price") {
					changed = omitScheduleFares(v) || changed
				}
			case "details":
				changed = normalizeQuoteFields(detailQuotes(row), code) || changed
				continue
			}
			switch n := v.(type) {
			case string:
				if isMissingQuoteDate(k, n) {
					delete(row, k)
					changed = true
				}
			case json.Number:
				if unavailable && (k == "price" || k == "total_price") && n == "0" {
					row[k] = nil
					changed = true
				} else if amount := displayQuoteNumber(row, k, n, code); amount != n {
					row[k] = amount
					changed = true
				}
			case map[string]any, []any:
				changed = normalizeQuoteFields(n, code) || changed
			}
		}
	}
	return changed
}

// A multimodal route can include a timetable-only leg. Only the
// itinerary carries the missing-fare flag. Walking is genuinely free.
func omitScheduleFares(v any) bool {
	changed := false
	legs, _ := v.([]any)
	for _, item := range legs {
		leg, _ := item.(map[string]any)
		if leg["price"] == json.Number("0") && leg["mode"] != "walk" {
			leg["price"] = nil
			changed = true
		}
	}
	return changed
}

// Site payloads are opaque. Only process the normalized quote
// collections attached by the detail adapters.
func detailQuotes(row map[string]any) any {
	details, _ := row["details"].(map[string]any)
	ref, _ := row["source_ref"].(map[string]any)
	switch ref["source"] {
	case "pricewin":
		return details["seller_quotes"]
	case "google_hotels":
		return details["prices"]
	case "booking", "booking.com":
		return details["rooms"]
	}
	if cost, ok := details["cost"].(map[string]any); ok && hasKey(cost, "quote_status") {
		return cost
	}
	return nil
}

func displayQuoteNumber(row map[string]any, key string, n json.Number, code string) json.Number {
	switch key {
	case "lead_in_price":
		if c, ok := row["lead_in_currency"].(string); ok {
			code = c
		}
	case "comparable_price", "comparable_total":
		if c, ok := row["comparable_currency"].(string); ok {
			code = c
		} else if hasKey(row, "duration_minutes") {
			// Ground-route comparisons can use a different (unstated)
			// currency from that of the provider's original price.
			return n
		}
	case "price_delta_pct":
		return json.Number(displayDecimal(n.String(), 2, false))
	case "price", "price_max", "max_price", "nightly_price", "total_price",
		"verified_nightly_price", "verified_total_price", "effective_nightly_price",
		"paid_nightly_price", "nightly_equivalent", "comparison_total", "taxes_and_fees",
		"all_in_price", "all_in_cost", "party_fare", "transfer_cost", "total_with_transfers",
		"savings", "amount", "price_delta", "quoted_total", "stay_subtotal", "single_stay_total", "known_total", "move_cost":
	default:
		return n
	}
	return json.Number(quoteAmount(n.String(), code, false))
}

func isMissingQuoteDate(key, value string) bool {
	if !strings.HasPrefix(value, "000") {
		return false
	}
	switch key {
	case "date", "departure", "arrival", "check_in", "check_out", "last_success":
	default:
		if !strings.HasSuffix(key, "_at") && !strings.HasSuffix(key, "_date") && !strings.HasSuffix(key, "_time") {
			return false
		}
	}
	if value == "0001-01-01" || value == "0000-00-00" || value == "0000-00-00T00:00:00Z" {
		return true
	}
	t, err := time.Parse(time.RFC3339, value)
	return err == nil && t.IsZero()
}

func summaryAmount(n float64, code string) string {
	return quoteAmount(strconv.FormatFloat(n, 'f', -1, 64), code, false)
}

func fixedSummaryAmount(n float64, code string) string {
	return quoteAmount(strconv.FormatFloat(n, 'f', -1, 64), code, true)
}

func quoteAmount(raw, code string, fixed bool) string {
	if !fixed && !strings.Contains(raw, ".") {
		return raw
	}
	unit, err := currency.ParseISO(code)
	if err != nil {
		return raw
	}
	digits, _ := currency.Standard.Rounding(unit)
	return displayDecimal(raw, digits, fixed)
}

// Round the displayed decimal, not a scaled binary float (e.g. 1.005).
// Preserve nonzero sub-minor amounts: a prorated night must never read as free.
func displayDecimal(raw string, digits int, fixed bool) string {
	_, fraction, _ := strings.Cut(raw, ".")
	if !fixed && len(fraction) <= digits || strings.ContainsAny(raw, "eE") || len(raw) > 64 {
		return raw
	}
	n, ok := new(big.Rat).SetString(raw)
	if !ok {
		return raw
	}
	s := n.FloatString(digits)
	if n.Sign() != 0 && strings.Trim(s, "-0.") == "" {
		return raw
	}
	if !fixed && digits > 0 {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	return s
}
