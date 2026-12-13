package mcp

import (
	"strings"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/providers"
)

func TestProviderTimeoutBreakdownMCP(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, e := range []providers.HealthEntry{
		{Provider: "pricewin", Status: "partial", Results: 53, ErrorClass: "timeout"},
		{Provider: "pricewin", Status: "partial", Results: 7, Error: "page limit"},
		{Provider: "pricewin", Status: "timeout"},
	} {
		if err := providers.LogHealthSync(e); err != nil {
			t.Fatal(err)
		}
	}
	text, result, failed := callTool(t, NewServer(), "provider_health", nil)
	if failed || !strings.Contains(text, "1 with results, 1 without results") {
		t.Fatalf("missing timeout breakdown: %s", text)
	}
	for _, raw := range result["providers"].([]any) {
		row := raw.(map[string]any)
		if row["provider"] != "pricewin" {
			continue
		}
		if row["partial_count"] != float64(2) || row["timeout_count"] != float64(1) || row["total_results"] != float64(60) ||
			row["timeout_with_results_count"] != float64(1) || row["timeout_without_results_count"] != float64(1) {
			t.Fatalf("unexpected MCP statistics: %+v", row)
		}
		return
	}
	t.Fatal("PriceWin missing from provider_health")
}
