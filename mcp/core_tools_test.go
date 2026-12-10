package mcp

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestCoreToolsUseRegisteredDefinitions(t *testing.T) {
	t.Setenv(smartToolModeEnv, " Core ")
	s := NewServer()
	response := s.handleToolsList(&Request{ID: 1, Method: "tools/list"})
	if response == nil || response.Error != nil {
		t.Fatalf("tools/list failed: %+v", response)
	}
	tools := response.Result.(ToolsListResult).Tools
	want := []string{
		"search_accommodations", "search_hotels", "search_hotel_by_name",
		"get_details", "hotel_rooms", "hotel_prices", "hotel_reviews",
		"search_flights", "search_dates", "search_ground", "search_cars",
		"providers_list", "list_filters", "list_amenities", "gottem_fetch", "all_tools_list", "travel",
	}
	var names []string
	for _, tool := range tools {
		names = append(names, tool.Name)
		if s.handlers[tool.Name] == nil || tool.Description == "" || tool.InputSchema.Type != "object" ||
			!reflect.DeepEqual(tool, s.toolDefs[tool.Name]) {
			t.Errorf("%q missing handler, contract or metadata", tool.Name)
		}
	}
	if !slices.Equal(names, want) {
		t.Fatalf("unexpected core list: %v, want %v", names, want)
	}
	// An unadvertised capability stays discoverable without contacting a provider.
	description := s.handleToolsCall(&Request{
		ID: 2, Method: "tools/call",
		Params: []byte(`{"name":"travel","arguments":{"action":"describe","intent":"get_weather"}}`),
	})
	if description == nil || description.Error != nil {
		t.Fatalf("describe get_weather: %+v", description)
	}
	if result, ok := description.Result.(ToolCallResult); !ok || result.IsError || result.StructuredContent == nil {
		t.Fatalf("missing get_weather contract: %+v", description.Result)
	}
}

func TestAllToolsListReflectsLiveRegistry(t *testing.T) {
	for _, mode := range []string{"core", "compact", "legacy"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv(smartToolModeEnv, mode)
			s := NewServer()
			called := stubTarget(t, s, "get_weather")
			result := s.handleToolsCall(&Request{
				ID: 1, Method: "tools/call",
				Params: []byte(`{"name":"all_tools_list","arguments":{}}`),
			})
			if result.Error != nil || *called != nil {
				t.Fatalf("unexpected call or registry error: %+v", result)
			}
			raw, err := json.Marshal(result.Result)
			if err != nil || len(raw) >= replyBudget {
				t.Fatalf("catalog response size %d bytes, error %v", len(raw), err)
			}
			var out struct {
				Content []ContentBlock `json:"content"`
				Catalog struct {
					Count   int            `json:"count"`
					Intents []travelIntent `json:"intents"`
				} `json:"structuredContent"`
			}
			if err := json.Unmarshal(raw, &out); err != nil {
				t.Fatal(err)
			}
			items := out.Catalog.Intents
			if len(items) != len(s.handlers)-1 || len(items) != out.Catalog.Count || len(out.Content) == 0 {
				t.Fatalf("got %d entries for %d handlers", len(items), len(s.handlers))
			}
			last := ""
			for _, item := range items {
				def, ok := s.toolDefs[item.Name]
				if !ok || item.Name == "list_sources" || last >= item.Name || item.Description == "" || item.Advertised != toolRegistered(s.tools, item.Name) {
					t.Fatalf("invalid catalog entry: %+v", item)
				}
				last = item.Name
				if !strings.Contains(out.Content[0].Text, item.Name+"(") {
					t.Errorf("plain text missing %s", item.Name)
				}
				for _, required := range def.InputSchema.Required {
					if !strings.Contains(item.Parameters, required+"*:") {
						t.Errorf("missing required %q in %+v", required, item)
					}
				}
				if item.Name == "search_flights" && (!strings.Contains(item.Parameters, "sources:string[]") || strings.Contains(item.Parameters, "currency:")) {
					t.Errorf("unexpected public search parameters %q", item.Parameters)
				}
			}
			if mode == "compact" {
				_, routed, failed := callTravel(t, s, map[string]any{"intent": "all_tools_list"})
				if failed || routed["dispatched_to"] != "all_tools_list" {
					t.Fatal("compact clients must reach the same registry via travel")
				}
			}
		})
	}
}
