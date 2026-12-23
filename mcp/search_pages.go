package mcp

import (
	"context"
	"fmt"
	"strings"

	"github.com/MikkoParkkola/trvl/internal/sources"
)

func searchPageTool() ToolDef {
	return ToolDef{
		Name: "search_page", Title: "Read next saved search page",
		Description:  "Read omitted ranked results with next_page_token from a previous search. No network request or price refresh. Follow next_page_token until absent.",
		InputSchema:  InputSchema{Type: "object", Properties: map[string]Property{"page_token": {Type: "string", Description: "Opaque next_page_token from the preceding response."}}, Required: []string{"page_token"}},
		OutputSchema: searchPageOutputSchema(), Annotations: &ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}
}

func (s *Server) readSearchPage(ctx context.Context, args map[string]any, _ ElicitFunc, _ SamplingFunc, _ ProgressFunc) ([]ContentBlock, any, error) {
	token := argString(args, "page_token")
	if len(args) != 1 || len(sources.From(ctx)) > 0 || len(token) != 34 || !strings.HasPrefix(token, "p_") {
		return nil, nil, fmt.Errorf("use only the page_token from a previous search")
	}
	page, ok := loadSearchPage(token)
	if !ok {
		return annotated("Saved page expired or is unavailable. Repeat the original search.", map[string]any{"status": "expired"})
	}
	tool, _ := page["search_tool"].(string)
	compact, _ := page["compact"].(bool)
	if searchCategory(tool) == "" {
		return annotated("Saved page expired or is unavailable. Repeat the original search.", map[string]any{"status": "expired"})
	}
	if !persistPageDetails(page) {
		return nil, nil, fmt.Errorf("search detail snapshot unavailable")
	}
	content, structured := renderSearchContent(tool, compact, publicPage(page))
	route, _ := ctx.Value(searchRouteKey{}).(*searchRoute)
	if !(&searchCapture{route: route}).fits(content, structured, compact) {
		return nil, nil, fmt.Errorf("saved page exceeds the response limit")
	}
	return content, structured, nil
}
