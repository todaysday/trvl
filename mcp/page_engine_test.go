package mcp

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/detailcache"
)

func TestSavedSearchPageChunks(t *testing.T) {
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	key, err := pageKey("p_")
	if err != nil {
		t.Fatal(err)
	}
	value := strings.Repeat("ж", 40001)
	if !saveSearchPage(key, map[string]any{"value": value}) {
		t.Fatal("save failed")
	}
	page, ok := loadSearchPage(key)
	if !ok || page["value"] != value {
		t.Fatal("page did not round trip")
	}
	var manifest savedSearchPage
	if !detailcache.Get(key, &manifest) || len(manifest.Chunks) < 2 {
		t.Fatal("page was not split")
	}
	if !detailcache.Put(manifest.Chunks[0], 42) {
		t.Fatal("failed to invalidate chunk")
	}
	if _, ok := loadSearchPage(key); ok {
		t.Fatal("accepted invalid chunk")
	}
}

func TestBothSearchModesAcrossPages(t *testing.T) {
	for tool, section := range map[string]string{"search_hotels": "hotels", "search_accommodations": "offers", "search_flights": "flights", "search_ground": "routes", "search_cars": "offers"} {
		for _, compact := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/%t", tool, compact), func(t *testing.T) {
				t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
				s := NewServer()
				c := searchCapture{server: s, category: searchCategory(tool), tool: tool, compact: compact, explicitOrder: true}
				rows := []any{}
				for i := 0; i < 16; i++ {
					rows = append(rows, map[string]any{"name": fmt.Sprintf("card-%02d", i), "price": i + 1, "terms": strings.Repeat("a", 14000)})
				}
				content, raw, err := c.prepareSearchPages(map[string]any{section: rows})
				if err != nil {
					t.Fatal(err)
				}
				seen := 0
				for n := 0; n < 20; n++ {
					body := raw.(map[string]any)
					if body["compact"] != compact || !searchPageFits(content, body, compact) {
						t.Fatal("invalid mode or size")
					}
					if compact {
						if body[section] != nil {
							t.Fatal("duplicated compact rows")
						}
						for _, row := range compactSectionRows(content[0].Text, section) {
							if row["name"] != fmt.Sprintf("card-%02d", seen) {
								t.Fatalf("order %d: %s", seen, row["name"])
							}
							seen++
						}
					} else {
						if strings.Contains(content[0].Text, "card-") {
							t.Fatal("full text duplicates cards")
						}
						for _, item := range body[section].([]any) {
							row := item.(map[string]any)
							if row["name"] != fmt.Sprintf("card-%02d", seen) || len(argString(row, "terms")) != 14000 {
								t.Fatalf("changed card %d", seen)
							}
							seen++
						}
					}
					token := argString(body, "next_page_token")
					if token == "" {
						if seen != len(rows) || n == 0 {
							t.Fatalf("got %d rows on %d pages", seen, n+1)
						}
						return
					}
					content, raw, err = s.readSearchPage(context.Background(), map[string]any{"page_token": token}, nil, nil, nil)
					if err != nil {
						t.Fatal(err)
					}
				}
				t.Fatal("pagination loop")
			})
		}
	}
}

func TestSingleSearchCardSize(t *testing.T) {
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	s := NewServer()
	for _, compact := range []bool{true, false} {
		for _, size := range []int{80000, 210000} {
			c := searchCapture{server: s, tool: "search_cars", category: searchCategory("search_cars"), compact: compact}
			content, raw, err := c.prepareSearchPages(map[string]any{"offers": []any{map[string]any{"name": "Car", "terms": strings.Repeat("a", size)}}})
			if err != nil {
				t.Fatal(err)
			}
			body := raw.(map[string]any)
			short := compact || size > 200000
			if (body["truncated"] == true) != short {
				t.Fatalf("unexpected truncation %v %d", compact, size)
			}
			var id string
			if compact {
				id = compactSectionRows(content[0].Text, "offers")[0]["detail_id"]
			} else {
				row := body["offers"].([]any)[0].(map[string]any)
				if !short && len(argString(row, "terms")) != size {
					t.Fatal("lost full card")
				}
				id = argString(row, "detail_id")
			}
			text, result, failed := callTool(t, s, "get_details", map[string]any{"detail_id": id})
			if failed || result["status"] == "expired" || result["search_snapshot"] == nil {
				t.Fatalf("detail lookup failed %.200s", text)
			}
		}
	}
}

func TestPageReplayAcrossProcesses(t *testing.T) {
	if token := os.Getenv("TRVL_TEST_PAGE_TOKEN"); token != "" {
		s := NewServer()
		args := map[string]any{"page_token": token}
		for i := 0; i < 2; i++ {
			_, raw, err := s.readSearchPage(context.Background(), args, nil, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			page := raw.(map[string]any)
			if page["compact"] != false || page["section"] != "offers" || page["status"] != "ok" {
				t.Fatal("lost saved page")
			}
			row := page["offers"].([]any)[0].(map[string]any)
			if row["price"] != float64(27) || len(argString(row, "terms")) != 110000 {
				t.Fatal("changed saved card")
			}
		}
		args["compact"] = true
		if _, _, err := s.readSearchPage(context.Background(), args, nil, nil, nil); err == nil {
			t.Fatal("accepted mode change")
		}
		return
	}
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	c := searchCapture{server: NewServer(), tool: "search_cars", category: searchCategory("search_cars")}
	row := map[string]any{"price": 27, "terms": strings.Repeat("x", 110000)}
	_, raw, err := c.prepareSearchPages(map[string]any{"offers": []any{row, row}})
	if err != nil {
		t.Fatal(err)
	}
	token := argString(raw.(map[string]any), "next_page_token")
	if token == "" {
		t.Fatal("missing continuation")
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestPageReplayAcrossProcesses$")
	cmd.Env = append(os.Environ(), "TRVL_TEST_PAGE_TOKEN="+token)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("child: %v %s", err, out)
	}
}

func TestPageWriteFailureIsExplicit(t *testing.T) {
	file, err := os.CreateTemp(t.TempDir(), "blocked")
	if err != nil {
		t.Fatal(err)
	}
	file.Close()
	t.Setenv("TRVL_DETAIL_CACHE_DIR", file.Name())
	for _, compact := range []bool{true, false} {
		c := searchCapture{server: NewServer(), tool: "search_cars", category: searchCategory("search_cars"), compact: compact}
		row := map[string]any{"name": "Car", "terms": strings.Repeat("x", 35000)}
		_, raw, err := c.prepareSearchPages(map[string]any{"offers": []any{row, row, row, row, row, row}})
		if err != nil {
			t.Fatal(err)
		}
		body := raw.(map[string]any)
		if body["page_unavailable"] != true || body["next_page_token"] != nil {
			t.Fatal("unusable continuation")
		}
		row["terms"] = strings.Repeat("x", 210000)
		if _, _, err := c.prepareSearchPages(map[string]any{"offers": []any{row}}); err == nil {
			t.Fatal("unreadable shortened card")
		}
	}
}
