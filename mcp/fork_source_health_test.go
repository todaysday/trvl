package mcp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestForkSourcesAppearInProviderHealth(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("TRVL_MCP_CONFIG", filepath.Join(home, "missing.json"))
	dir := filepath.Join(home, ".trvl")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	data := `{"ts":"2026-12-10T00:00:00Z","provider":"12go","op":"ground","status":"ok","latency_ms":42,"results":7}` + "\n" +
		`{"ts":"2026-12-10T00:00:01Z","provider":"12go","op":"ground","status":"error","error_class":"partial","results":9}` + "\n" +
		`{"ts":"2026-12-10T00:00:02Z","provider":"ghotels","op":"hotels","status":"ok","results":20}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "health.jsonl"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	_, response, err := handleProviderHealth(context.Background(), nil, nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Providers []struct {
			Provider      string  `json:"provider"`
			LastStatus    string  `json:"last_status"`
			LastOperation string  `json:"last_operation"`
			Configuration string  `json:"configuration_status"`
			TotalCalls    int     `json:"total_calls"`
			PartialCount  int     `json:"partial_count"`
			ErrorCount    int     `json:"error_count"`
			TotalResults  int     `json:"total_results"`
			LastResults   int     `json:"last_results"`
			UsableRate    float64 `json:"usable_rate"`
		} `json:"providers"`
	}
	if err := json.Unmarshal(encoded, &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Providers) != 8 {
		t.Fatalf("expected 6 adapters and 2 native sources, got %d", len(result.Providers))
	}
	for _, p := range result.Providers {
		if (p.Provider == "google_hotels" || p.Provider == "google_flights") && p.Configuration != "built_in" {
			t.Fatalf("incorrect native configuration: %+v", p)
		}
		if p.Provider == "12go" {
			if p.PartialCount != 1 || p.ErrorCount != 0 || p.TotalResults != 16 || p.LastResults != 9 || p.UsableRate != 1 ||
				p.LastStatus != "partial" || p.LastOperation != "ground" || p.TotalCalls != 2 || p.Configuration != "not_configured" {
				t.Fatalf("unexpected source health: %+v", p)
			}
		} else if p.LastStatus != "not_checked" {
			t.Fatalf("unobserved source reported checked: %+v", p)
		}
	}
	_, listing, err := handleListProviders(context.Background(), nil, nil, nil, nil, testRegistry(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	items := listing.(map[string]any)["providers"].([]map[string]any)
	for _, item := range items {
		if item["id"] == "12go" && (item["health_status"] != "partial" || item["health_operation"] != "ground" || item["health_checked_at"] != "2026-12-10T00:00:01Z") {
			t.Fatalf("provider listing lost latest health: %#v", item)
		}
	}
}
