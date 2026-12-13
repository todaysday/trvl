package mcp

func hotelSortingCapabilitiesSchema() map[string]any {
	return map[string]any{
		"type": "object", "required": []string{"upstream_orders", "fallback_scope"},
		"properties": map[string]any{
			"upstream_orders": schemaArray(map[string]any{
				"type": "object", "required": []string{"sort", "sort_order", "source_order"},
				"properties": map[string]any{
					"sort": schemaString(), "sort_order": schemaString(),
					"source_order": schemaStringDesc("Implemented upstream selector, applied before source pagination."),
					"price_basis":  schemaStringDesc("Source monetary basis, which may exclude fees or use advertised monthly rent."),
				},
			}),
			"fallback_scope": schemaStringDesc("fetched_results: unsupported orders cannot select the best unseen source rows."),
			"limitations":    schemaStringArrayDesc("Confirmed limits of the implemented source ordering."),
		},
	}
}

func hotelOrderingBySourceSchema() map[string]any {
	return map[string]any{
		"type":        "object",
		"description": "Ordering coverage by source for completed or partial searches. Read provider_statuses for failed or skipped sources. Scope concerns provider pagination, not a globally complete ranking or guaranteed final checkout total.",
		"additionalProperties": map[string]any{
			"type": "object", "required": []string{"sort", "sort_order", "scope", "provider_status"},
			"properties": map[string]any{
				"sort": schemaString(), "sort_order": schemaString(), "provider_status": schemaString(), "defaulted": schemaBoolDesc("The dated search used total_price because sort was omitted."),
				"scope":              schemaStringDesc("upstream_before_pagination when the adapter sends the requested order before source page limits; fetched_results otherwise. If no comparable local field exists, original source order is retained with a limitation."),
				"source_order":       schemaStringDesc("Actual native preselection, if implemented. It can remain present with fetched_results when its price basis differs from the requested total."),
				"source_price_basis": schemaString(),
				"limitations":        schemaStringArray(),
			},
		},
	}
}
