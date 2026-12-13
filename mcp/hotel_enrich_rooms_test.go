package mcp

import "testing"

func TestHotelDiscoveryEnrichmentOptIn(t *testing.T) {
	for _, test := range []struct {
		args    map[string]any
		enabled bool
	}{
		{nil, false}, {map[string]any{"enrich_rooms": true}, true}, {map[string]any{"enrich_rooms": false}, false},
	} {
		req, err := buildHotelSearchRequest(mergeArgs(budgetHotelArgs, test.args))
		if err != nil || req.Options.EnrichRooms != test.enabled {
			t.Fatalf("wrong enrichment for %v: %t %v", test.args, req.Options.EnrichRooms, err)
		}
	}
}
