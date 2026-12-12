package mcp

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
)

func allToolsListTool() ToolDef {
	return ToolDef{
		Name: "all_tools_list", Title: "List all trvl tools",
		Description: "Discover all trvl tools, including capabilities available through travel. No arguments needed. Returns names, purposes, parameters (* required) and whether each tool is advertised directly.",
		InputSchema: InputSchema{Type: "object", Properties: map[string]Property{}},
		OutputSchema: map[string]any{
			"type": "object", "properties": map[string]any{
				"count": schemaInt(), "guide": schemaString(),
				"intents": schemaArray(map[string]any{"type": "object", "properties": map[string]any{
					"name": schemaString(), "description": schemaString(), "parameters": schemaString(),
					"advertised": schemaBool(), "read_only": schemaBool(),
				}}),
			},
		},
		Annotations: &ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}
}

type travelIntent struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Parameters  string `json:"parameters"`
	Advertised  bool   `json:"advertised"`
	ReadOnly    bool   `json:"read_only"`
}

// Show the exact accepted keys, keeping full descriptions and output schemas
// out of the index. They would dwarf the result for a client discovering tools.
func intentParameters(schema InputSchema) string {
	var required, optional []string
	for _, name := range slices.Sorted(maps.Keys(schema.Properties)) {
		p := schema.Properties[name]
		kind := p.Type
		if kind == "array" && p.Items != nil {
			kind = p.Items.Type + "[]"
		}
		if slices.Contains(schema.Required, name) {
			required = append(required, name+"*:"+kind)
		} else {
			optional = append(optional, name+":"+kind)
		}
	}
	// Structured clients get the full type for every parameter.
	return strings.Join(append(required, optional...), ",")
}

func (s *Server) listTravelIntents(_ context.Context, _ map[string]any, _ ElicitFunc, _ SamplingFunc, _ ProgressFunc) ([]ContentBlock, any, error) {
	advertised := make(map[string]bool, len(s.tools))
	for _, tool := range s.tools {
		advertised[tool.Name] = true
	}
	const guide = "Call advertised tools directly. For others use travel with intent and params. * marks required arguments. For a full schema use travel with intent and action describe."
	var text strings.Builder
	text.WriteString(guide)
	var intents []travelIntent
	for _, name := range slices.Sorted(maps.Keys(s.toolDefs)) {
		if s.handlers[name] == nil || name == "list_sources" {
			continue
		}
		def := s.toolDefs[name]
		summary, _, _ := strings.Cut(def.Description, ". ")
		if summary == "" || len(summary) > 150 && def.Title != "" {
			summary = def.Title
		}
		entry := travelIntent{
			Name: name, Description: strings.Join(strings.Fields(summary), " "),
			Parameters: intentParameters(def.InputSchema), Advertised: advertised[name],
			ReadOnly: def.Annotations != nil && def.Annotations.ReadOnlyHint,
		}
		intents = append(intents, entry)
		// Keep the text copy within the response limit as the registry grows.
		// Preserve every key and required marker, with types in structuredContent.
		keys := strings.Split(entry.Parameters, ",")
		for i, key := range keys {
			keys[i], _, _ = strings.Cut(key, ":")
		}
		fmt.Fprintf(&text, "\n%s(%s) — %s", name, strings.Join(keys, ","), entry.Description)
	}
	return []ContentBlock{{Type: "text", Text: text.String()}}, map[string]any{
		"count": len(intents), "guide": guide, "intents": intents,
	}, nil
}
