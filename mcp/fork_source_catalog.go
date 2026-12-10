package mcp

import (
	"slices"

	"github.com/MikkoParkkola/trvl/internal/sources"
	"github.com/MikkoParkkola/trvl/internal/travelmcp"
)

type forkSource struct {
	ID   string
	Name string
	Type string
}

// These are the independent MCPs and adapters added by this fork. The search
// catalog is the authority for the domains in which each source participates.
var forkSources = []forkSource{
	{"openbnb", "Airbnb", "mcp"},
	{"ghotels", "Google Hotels MCP", "mcp"},
	{"pricewin", "PriceWin", "mcp"},
	{"virail", "Virail", "mcp"},
	{"go2trip", "Go2Trip", "mcp"},
	{"hotelscombined", "HotelsCombined", "adapter"},
	{"12go", "12Go", "adapter"},
}

func listForkSources() []map[string]any {
	result := make([]map[string]any, 0, len(forkSources))
	for _, source := range forkSources {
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
