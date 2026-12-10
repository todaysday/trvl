package mcp

import (
	"slices"

	"github.com/MikkoParkkola/trvl/internal/providers"
	"github.com/MikkoParkkola/trvl/internal/sources"
	"github.com/MikkoParkkola/trvl/internal/travelmcp"
)

func listForkSources() []map[string]any {
	all := providers.ForkSources()
	result := make([]map[string]any, 0, len(all))
	for _, source := range all {
		categories := make([]string, 0, 3)
		for _, category := range []sources.Category{sources.Hotels, sources.Flights, sources.Ground} {
			if slices.Contains(sources.Valid(category), source.ID) {
				categories = append(categories, string(category))
			}
		}
		result = append(result, map[string]any{
			"id": source.ID, "name": source.Name, "type": source.Type,
			"categories": categories, "configuration_status": travelmcp.ConfigurationStatus(source.ID),
			"health_status": "not_checked",
		})
	}
	return result
}
