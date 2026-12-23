package mcp

import (
	"encoding/json"
	"slices"
	"strings"
)

const searchPageBudget = 200_000

// OpenCode joins text and resource URIs after decoding the MCP envelope.
func searchPageFits(content []ContentBlock, body any, compact bool) bool {
	if compact {
		var text strings.Builder
		lastLF := false
		for _, b := range content {
			part := b.Text
			if b.Type == "resource_link" {
				part = b.URI
			} else if b.Type != "text" {
				continue
			}
			if text.Len() > 0 && !lastLF {
				text.WriteByte('\n')
			}
			text.WriteString(part)
			lastLF = strings.HasSuffix(text.String(), "\n")
			if text.Len() > 51200 {
				return false
			}
		}
		lines := strings.Count(text.String(), "\n")
		if text.Len() > 0 && !lastLF {
			lines++
		}
		if lines > 2000 {
			return false
		}
	}
	raw, err := json.Marshal(ToolCallResult{Content: content, StructuredContent: body})
	return err == nil && len(raw) <= searchPageBudget
}

// The standard continuation call has a fixed-length opaque token.
func searchResultFits(content []ContentBlock, body any, compact bool) bool {
	return searchPageFits(content, travelSmartResult{Intent: "search_page", DispatchedTo: "search_page", Params: map[string]any{"page_token": strings.Repeat("x", 34)}, Result: body}, compact)
}

type searchRouteKey struct{}
type searchRoute struct {
	envelope travelSmartResult
	extra    []ContentBlock
}

func (c *searchCapture) fits(content []ContentBlock, body any, compact bool) bool {
	content = slices.Concat(content, c.extra)
	if c.route != nil {
		envelope := c.route.envelope
		envelope.Result = body
		body = envelope
		content = append(content, c.route.extra...)
	}
	return searchPageFits(content, body, compact)
}
