package mcp

import (
	"fmt"
	"strings"
	"testing"
)

func TestPriceUnverifiedPages(t *testing.T) {
	for _, tool := range []string{"search_hotels", "search_accommodations"} {
		for _, compact := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/%t", tool, compact), func(t *testing.T) {
				t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
				s := NewServer()
				c := searchCapture{server: s, category: searchCategory(tool), tool: tool, compact: compact}
				rows := make([]any, 120)
				for i := range rows {
					rows[i] = map[string]any{"name": fmt.Sprintf("card-%02d", i), "price_reason": "missing_price", "booking_url": "https://example.org/" + strings.Repeat("x", 2200) + fmt.Sprint(i)}
				}
				content, raw, err := c.prepareSearchPages(map[string]any{"price_unverified": rows})
				seen := 0
				for page := 1; page <= len(rows); page++ {
					if err != nil {
						t.Fatal(err)
					}
					body := raw.(map[string]any)
					if !searchPageFits(content, body, compact) || argInt(body, "count", 0) != 0 || argInt(body, "matching_count", 0) != 0 {
						t.Fatal("invalid counts or size")
					}
					check := func(name, reason, id string) {
						if name != fmt.Sprintf("card-%02d", seen) || reason != "missing_price" || id == "" {
							t.Fatalf("row %d: %s %s %s", seen, name, reason, id)
						}
						seen++
					}
					before := seen
					if compact {
						for _, r := range compactSectionRows(content[0].Text, "price_unverified") {
							check(r["name"], r["price_reason"], r["detail_id"])
						}
					} else {
						for _, v := range body["price_unverified"].([]any) {
							r := v.(map[string]any)
							check(argString(r, "name"), argString(r, "price_reason"), argString(r, "detail_id"))
						}
					}
					if seen == before || seen-before != argInt(body, "price_unverified_count", 0) {
						t.Fatalf("page %d rows %d count %v", page, seen-before, body["price_unverified_count"])
					}
					token := argString(body, "next_page_token")
					if token == "" {
						if seen != len(rows) || page < 2 {
							t.Fatalf("seen %d pages %d", seen, page)
						}
						return
					}
					content, raw, err = s.readSearchPage(t.Context(), map[string]any{"page_token": token}, nil, nil, nil)
				}
				t.Fatal("pagination loop")
			})
		}
	}
}
