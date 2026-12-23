package mcp

// Full successful accommodation pages must contain offers; compact pages carry
// their rows in text and errors do not promise a result array.
func fullAccommodationOffersCondition() map[string]any {
	return map[string]any{
		"if": map[string]any{"properties": map[string]any{
			"success": map[string]any{"const": true}, "compact": map[string]any{"const": false},
		}, "required": []string{"success", "compact"}},
		"then": map[string]any{"required": []string{"offers"}},
	}
}

func searchPageOutputSchema() interface{} {
	return map[string]any{"type": "object", "properties": map[string]any{
		"status": schemaString(), "search_tool": schemaString(), "compact": schemaBool(),
		"count": schemaInt(), "page_count": schemaInt(), "next_page_token": schemaString(),
		"page_unavailable": schemaBool(), "detail_params": schemaObject(),
		"price_unverified": schemaArray(schemaObject()), "price_unverified_count": schemaInt(),
		"hotels": schemaArray(schemaObject()), "offers": schemaArray(schemaObject()),
		"candidates": schemaArray(schemaObject()), "rejected_offers": schemaArray(schemaObject()),
		"monthly_alternatives": schemaArray(schemaObject()), "date_alternatives": schemaArray(schemaObject()),
		"split_stays": schemaArray(schemaObject()), "flights": schemaArray(schemaObject()),
		"routes": schemaArray(schemaObject()), "budget_unverified": schemaArray(schemaObject()),
		"cabin_unverified": schemaArray(schemaObject()),
	}, "allOf": []any{map[string]any{
		"if": map[string]any{"properties": map[string]any{
			"status": map[string]any{"const": "ok"}, "search_tool": map[string]any{"const": "search_accommodations"},
			"compact": map[string]any{"const": false},
		}, "required": []string{"status", "search_tool", "compact"}},
		"then": map[string]any{"required": []string{"offers"}},
	}}}
}
