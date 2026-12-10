package mcp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/providers"
	"github.com/MikkoParkkola/trvl/internal/travelmcp"
)

func TestForkProviderControlsUseSharedState(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, "connections.json")
	if err := os.WriteFile(path, []byte(`{"mcpServers":{"12go":{},"hotelscombined":{}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRVL_MCP_CONFIG", path)
	stateDir := filepath.Join(home, ".trvl")
	if err := os.MkdirAll(stateDir, 0700); err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(stateDir, "provider-state.json")
	if err := os.WriteFile(statePath, []byte(`{"schema_version":1,"providers":{"unrelated-native":{"enabled":true}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	reg, err := providers.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"id": "12go"}
	if _, _, err := handleRemoveProvider(context.Background(), args, nil, nil, nil, reg, nil); err != nil {
		t.Fatal(err)
	}
	_, status := travelmcp.SearchGround(context.Background(), "12go", travelmcp.GroundRequest{})
	if status.Status != models.StatusDisabled || travelmcp.ConfigurationStatus("hotelscombined") != "configured" {
		t.Fatalf("disabled source affected search or another source: %+v", status)
	}
	_, checked, err := handleTestProvider(context.Background(), args, nil, nil, nil, reg, nil)
	if err != nil || checked.(map[string]any)["status"] != models.StatusDisabled {
		t.Fatalf("disabled diagnostic = %#v, %v", checked, err)
	}
	if _, _, err := handleConfigureProvider(context.Background(), args, nil, nil, nil, reg, nil); err != nil {
		t.Fatal(err)
	}
	if got := travelmcp.ConfigurationStatus("12go"); got != "configured" {
		t.Fatalf("enabled status = %s", got)
	}
	var state struct {
		Providers map[string]struct {
			Enabled bool `json:"enabled"`
		} `json:"providers"`
	}
	data, err := os.ReadFile(statePath)
	if err != nil || json.Unmarshal(data, &state) != nil || !state.Providers["unrelated-native"].Enabled {
		t.Fatalf("unrelated provider state was not preserved: %s (%v)", data, err)
	}
	if _, _, err := handleConfigureProvider(context.Background(), map[string]any{"id": "openbnb"}, nil, nil, nil, reg, nil); err == nil {
		t.Fatal("enabled source without connection configuration")
	}
	shipped := reg.ListShipped()
	if len(shipped) == 0 {
		t.Fatal("expected reviewed native provider definitions")
	}
	nativeID := shipped[0].ID
	if _, _, err := handleConfigureProvider(context.Background(), map[string]any{"id": nativeID}, nil, nil, nil, reg, nil); err != nil {
		t.Fatal(err)
	}
	if !reg.IsEnabled(nativeID) {
		t.Fatal("native provider was not enabled")
	}
	if _, _, err := handleRemoveProvider(context.Background(), map[string]any{"id": nativeID}, nil, nil, nil, reg, nil); err != nil || reg.IsEnabled(nativeID) {
		t.Fatalf("native provider was not disabled: %v", err)
	}
}

func TestOldConnectionSwitchRequiresMigration(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, "connections.json")
	if err := os.WriteFile(path, []byte(`{"mcpServers":{"12go":{"enabled":false}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRVL_MCP_CONFIG", path)
	if status := travelmcp.ConfigurationStatus("12go"); status != "invalid_configuration" {
		t.Fatalf("old switch was silently ignored: %s", status)
	}
	if err := os.WriteFile(path, []byte(`{"mcpServers":{"12go":{"Enabled":false}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if status := travelmcp.ConfigurationStatus("12go"); status != "invalid_configuration" {
		t.Fatalf("mixed-case old switch was silently ignored: %s", status)
	}
}
