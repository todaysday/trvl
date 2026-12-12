package mcp

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestForkSourceCatalogConfigurationAndCategories(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, "sources.json")
	config := `{"mcpServers":{"openbnb":{"command":"private-command"},"hotelscombined":{},"12go":{}}}`
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRVL_MCP_CONFIG", path)
	stateDir := filepath.Join(home, ".trvl")
	if err := os.MkdirAll(stateDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "provider-state.json"), []byte(`{"schema_version":1,"providers":{"12go":{"enabled":false}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	entries := listForkSources()
	byID := make(map[string]map[string]any, len(entries))
	for _, entry := range entries {
		byID[entry["id"].(string)] = entry
	}
	if byID["ghotels"] != nil {
		t.Fatal("removed bridge still listed")
	}
	for id, status := range map[string]string{"openbnb": "configured", "hotelscombined": "configured", "12go": "disabled", "pricewin": "not_configured", "virail": "not_configured", "go2trip": "not_configured"} {
		if byID[id]["configuration_status"] != status || byID[id]["health_status"] != "not_checked" {
			t.Fatalf("%s status: %#v", id, byID[id])
		}
	}
	if !reflect.DeepEqual(byID["virail"]["categories"], []string{"flights", "ground"}) || !reflect.DeepEqual(byID["hotelscombined"]["categories"], []string{"hotels"}) {
		t.Fatalf("incorrect categories: %#v", byID)
	}
	if err := os.WriteFile(path, []byte(`{`), 0600); err != nil {
		t.Fatal(err)
	}
	if status := listForkSources()[0]["configuration_status"]; status != "invalid_configuration" {
		t.Fatalf("malformed configuration status: %v", status)
	}
}
