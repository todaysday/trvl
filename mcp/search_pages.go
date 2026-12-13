package mcp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/MikkoParkkola/trvl/internal/detailcache"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

// A page token is independent of provider cursors. It addresses only results
// that already passed ranking and filters. No parameters can change the query.
func searchPageTool() ToolDef {
	return ToolDef{
		Name: "search_page", Title: "Read next saved search page",
		Description:  "Read omitted ranked results with next_page_token from a previous search. No network request or price refresh. Follow next_page_token until absent.",
		InputSchema:  InputSchema{Type: "object", Properties: map[string]Property{"page_token": {Type: "string", Description: "Opaque next_page_token from the preceding response."}}, Required: []string{"page_token"}},
		OutputSchema: schemaObject(), Annotations: &ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}
}

type searchList struct {
	section string
	n       int
	rows    func() any
}

func keepResults[T any](ctx context.Context, section string, rows []T) {
	if c, ok := ctx.Value(captureKey{}).(*searchCapture); ok && len(rows) > 0 {
		c.lists = append(c.lists, searchList{section, len(rows), func() any { return rows }})
	}
}

type resultPage struct {
	Compact  bool             `json:"compact,omitempty"`
	Tool     string           `json:"search_tool"`
	Section  string           `json:"section"`
	Captured string           `json:"captured_at"`
	Params   map[string]any   `json:"detail_params"`
	Rows     []map[string]any `json:"rows"`
	Next     string           `json:"next_page_token,omitempty"`
	Location string           `json:"location,omitempty"`
}

// The first page can pin a best-rated hotel or nonstop flight from any
// position. Subtract the exact visible multiset, never just its length.
func missingRows(list searchList, shown []any) ([]any, error) {
	tree, err := sanitizeStructured(list.rows())
	if err != nil {
		return nil, err
	}
	key := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	counts := make(map[string]int, len(shown))
	for _, raw := range shown {
		counts[key(raw)]++
	}
	missing := make([]any, 0, list.n-len(shown))
	for _, raw := range tree.([]any) {
		k := key(raw)
		if counts[k] > 0 {
			counts[k]--
			continue
		}
		missing = append(missing, raw)
	}
	if len(missing) != list.n-len(shown) {
		return nil, fmt.Errorf("visible search rows differed from ranked results")
	}
	return missing, nil
}

func (c *searchCapture) storePages(body, params map[string]any, now string) (string, bool) {
	if c.server == nil {
		return "", true
	}
	var pages []detailcache.Item
	var last *resultPage
	for _, list := range c.lists {
		shown, _ := body[list.section].([]any)
		if list.n <= len(shown) {
			continue
		}
		rows, err := missingRows(list, shown)
		if err != nil {
			return "", false
		}
		if c.category == sources.Hotels {
			attachMonthlyDetailParams(map[string]any{list.section: rows}, params)
		}
		size := 0
		first := len(pages)
		for _, raw := range rows {
			row, ok := raw.(map[string]any)
			if !ok {
				return "", false
			}
			if row["source_refs"] == nil {
				if refs := c.references(row); len(refs) > 0 {
					row["source_refs"] = refs
				}
			}
			cost := encodedSize(row) + detailIDBytes + 2
			if last == nil || last.Section != list.section || size+cost > replyBudget-1600 || len(last.Rows) >= 80 {
				if len(pages) >= 64 {
					return "", false
				}
				var nonce [16]byte
				if _, err := rand.Read(nonce[:]); err != nil {
					return "", false
				}
				key := "p_" + hex.EncodeToString(nonce[:])
				if last != nil {
					last.Next = key
				}
				last = &resultPage{Compact: c.compact, Tool: c.tool, Section: list.section, Captured: now, Params: params, Location: c.location}
				size = encodedSize(last)
				pages = append(pages, detailcache.Item{Key: key, Value: last})
			}
			if size+cost > replyBudget-1600 {
				return "", false
			}
			size += cost
			last.Rows = append(last.Rows, row)
		}
		// The greedy split minimizes pages in rank order. If its last page
		// is sparse, share the final two within the original byte budget.
		if len(pages)-first >= 2 {
			balanceSavedPages(pages[len(pages)-2].Value.(*resultPage), last)
		}
	}
	if len(pages) == 0 {
		return "", true
	}
	for _, ok := range detailcache.PutMany(pages...) {
		if !ok {
			return "", false
		}
	}
	return pages[0].Key, true
}

func balanceSavedPages(left, right *resultPage) {
	if left.Section != right.Section || len(right.Rows)*2 >= len(left.Rows) {
		return
	}
	space := replyBudget - 1600 - encodedSize(right) - len(right.Rows)*detailIDBytes
	cut := len(left.Rows)
	target := (cut + len(right.Rows) + 1) / 2
	for cut > target {
		cost := encodedSize(left.Rows[cut-1]) + detailIDBytes + 2
		if cost > space {
			break
		}
		space -= cost
		cut--
	}
	if cut < len(left.Rows) {
		right.Rows = append(left.Rows[cut:len(left.Rows):len(left.Rows)], right.Rows...)
		left.Rows = left.Rows[:cut:cut]
	}
}

func (s *Server) readSearchPage(ctx context.Context, args map[string]any, _ ElicitFunc, _ SamplingFunc, _ ProgressFunc) ([]ContentBlock, any, error) {
	token := argString(args, "page_token")
	if len(args) != 1 || len(sources.From(ctx)) > 0 || len(token) != 34 || !strings.HasPrefix(token, "p_") {
		return nil, nil, fmt.Errorf("use only the page_token from a previous search")
	}
	var p resultPage
	if !detailcache.Get(token, &p) || len(p.Rows) == 0 || searchCategory(p.Tool) == "" {
		return annotated("Saved page expired or is unavailable. Repeat the original search.", map[string]any{"status": "expired"})
	}
	original := p
	if p.Compact {
		p.mergeCompactPages()
	}
	entries := make([]map[string]any, len(p.Rows))
	for i, row := range p.Rows {
		params := p.Params
		if v, ok := row["detail_params"].(map[string]any); ok {
			params = v
		}
		snap := searchSnapshot(row)
		if p.Location != "" {
			snap["location"] = p.Location
		}
		entries[i] = map[string]any{"detail_params": params, "search_snapshot": snap, "captured_at": p.Captured, "source_refs": row["source_refs"]}
	}
	partial := false
	for i, id := range s.saveDetails(entries) {
		if id != "" {
			p.Rows[i]["detail_id"] = id
		} else {
			partial = true
		}
	}
	if p.Compact {
		if partial {
			// The unmerged page fits with all standalone references.
			p = original
			p.Compact = false
		} else {
			for i, row := range p.Rows {
				p.Rows[i] = compactSearchRow(row, p.Params)
			}
		}
	}
	out := map[string]any{"status": "ok", "search_tool": p.Tool, "section": p.Section, p.Section: p.Rows, "page_count": len(p.Rows), "detail_params": p.Params, "captured_at": p.Captured, "from_snapshot": true}
	if p.Compact {
		out["compact"] = true
	}
	if p.Next != "" {
		out["next_page_token"] = p.Next
	}
	if partial {
		out["detail_metadata_partial"] = true
	}
	msg := fmt.Sprintf("Saved %s results from %s (%s). Prices have not been refreshed. Apply the original search's coverage and verification caveats.", p.Section, p.Tool, p.Captured)
	content := pointerContentBlocks(msg)
	if encodedSize(ToolCallResult{Content: content, StructuredContent: out}) >= replyBudget {
		return nil, nil, fmt.Errorf("saved page exceeds the response limit")
	}
	return content, out, nil
}
