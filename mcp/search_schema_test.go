package mcp

import (
	"encoding/json"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
)

func TestSearchOutputSchemasValidateModes(t *testing.T) {
	tests := []struct {
		name          string
		schema        any
		compact, full map[string]any
	}{
		{"hotels", hotelSearchOutputSchema(), map[string]any{"success": true, "count": 0, "compact": true}, map[string]any{"success": true, "count": 0, "compact": false, "hotels": []any{}}},
		{"accommodations", accommodationSearchOutputSchema(), map[string]any{"success": true, "count": 0, "compact": true}, map[string]any{"success": true, "count": 0, "compact": false, "offers": []any{}}},
		{"flights", flightSearchOutputSchema(), map[string]any{"success": true, "count": 0, "compact": true}, map[string]any{"success": true, "count": 0, "compact": false, "flights": []any{}}},
		{"ground", groundSearchOutputSchema(), map[string]any{"success": true, "count": 0, "compact": true}, map[string]any{"success": true, "count": 0, "compact": false, "routes": []any{}}},
		{"cars", carSearchOutputSchema(), map[string]any{"success": true, "count": 0, "compact": true}, map[string]any{"success": true, "count": 0, "compact": false, "offers": []any{}}},
		{"page", searchPageOutputSchema(), map[string]any{"status": "ok", "search_tool": "search_accommodations", "compact": true}, map[string]any{"status": "ok", "search_tool": "search_accommodations", "compact": false, "offers": []any{}}},
		{"travel", travelTool().OutputSchema, map[string]any{"dispatched_to": "search_accommodations", "result": map[string]any{"success": true, "count": 0, "compact": true}}, map[string]any{"dispatched_to": "search_accommodations", "result": map[string]any{"success": true, "count": 0, "compact": false, "offers": []any{}}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			raw, err := json.Marshal(tt.schema)
			if err != nil {
				t.Fatal(err)
			}
			var schema jsonschema.Schema
			if err := json.Unmarshal(raw, &schema); err != nil {
				t.Fatal(err)
			}
			resolved, err := schema.Resolve(nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, v := range []map[string]any{tt.compact, tt.full} {
				if err := resolved.Validate(v); err != nil {
					t.Errorf("validate %v: %v", v, err)
				}
			}
			if tt.name == "accommodations" {
				if err := resolved.Validate(map[string]any{"success": false, "count": 0, "compact": false, "error": "unavailable"}); err != nil {
					t.Errorf("error response: %v", err)
				}
			}
			if tt.name == "accommodations" || tt.name == "page" || tt.name == "travel" {
				invalid := tt.full
				if tt.name == "travel" {
					invalid = tt.full["result"].(map[string]any)
				}
				delete(invalid, "offers")
				if err := resolved.Validate(tt.full); err == nil {
					t.Error("full accommodation response without offers accepted")
				}
			}
		})
	}
}
