package mcp

import (
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
	"strings"
	"testing"
)

func TestCompactModeRankAndSavedPages(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	rows := budgetHotelFixture(246, 1350)
	for i := range rows {
		rows[i].SourceRefs = []models.SourceRef{{Source: "openbnb", Namespace: "airbnb", ID: "12345"}}
		rows[i].BookingURL = "https://www.airbnb.com/rooms/12345?q=" + strings.Repeat("z", 1100)
		rows[i].PriceWarnings = []string{"unverified"}
	}
	stubHotelSearch(t, rows)
	normal := replyBody(t, callGroundTool(t, "search_hotels", mergeArgs(budgetHotelArgs, map[string]any{"compact": false})))
	if normal["compact"] != nil {
		t.Fatal("explicit compact=false must return full rows")
	}
	args := mergeArgs(budgetHotelArgs, nil)
	delete(args, "compact")
	first := callGroundTool(t, "search_hotels", args)
	assertUnderPromise(t, first)
	body := replyBody(t, first)
	n := argInt(body, "count", 0)
	t.Logf("first page normal %d compact %d", argInt(normal, "count", 0), n)
	if n < 2*argInt(normal, "count", 0) || n+argInt(body, "budget_omitted", 0) != len(rows) {
		t.Fatal(n)
	}
	total := 0
	for page := 0; ; page++ {
		if body["compact"] != true || page > 3 {
			t.Fatalf("page %d lost compact mode", page)
		}
		for i, v := range body["hotels"].([]any) {
			r := v.(map[string]any)
			if r["name"] != rows[total].Name || r["price_warnings"] == nil || r["description"] != nil || r["booking_url"] != nil || r["currency"] != "EUR" || r["price"] != rows[total].Price {
				t.Fatalf("row %d %v", total, r)
			}
			if i == 0 {
				entry, ok := NewServer().loadDetail(argString(r, "detail_id"))
				if !ok || entry["source_refs"] == nil {
					t.Fatal("no detail")
				}
				snap := entry["search_snapshot"].(map[string]any)
				if snap["booking_url"] != rows[total].BookingURL {
					t.Fatal("shortened snapshot")
				}
			}
			total++
		}
		token := argString(body, "next_page_token")
		if token == "" {
			break
		}
		next := callGroundTool(t, "travel", map[string]any{"intent": "search_page", "params": map[string]any{"page_token": token}})
		assertUnderPromise(t, next)
		body = replyBody(t, next)
	}
	if total != len(rows) {
		t.Fatal(total)
	}
}

func TestCompactModeFareAndWarning(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	stubFlightSearch(t, budgetFlightFixture(95, 1350))
	c := callGroundTool(t, "search_flights", mergeArgs(budgetFlightArgs, map[string]any{"compact": true}))
	assertUnderPromise(t, c)
	b := replyBody(t, c)
	if b["compact"] != true || argInt(b, "count", 0) < 30 {
		t.Fatal(b["count"])
	}
	for _, v := range b["flights"].([]any) {
		r := v.(map[string]any)
		if r["detail_id"] == nil || r["booking_url"] != nil || r["price"] == nil || r["legs"] == nil {
			t.Fatal("missing itinerary")
		}
	}
	r := map[string]any{"sources": []any{map[string]any{"warnings": []string{"mismatch"}, "charge_status": map[string]any{"taxes": "unknown"}, "booking_url": strings.Repeat("z", 400)}}, "final_trip_cost_ready": false, "route_cost": map[string]any{"passengers": 2}}
	s := compactSearchRow(r, nil)
	q := s["sources"].([]any)[0].(map[string]any)
	if q["charge_status"] == nil || q["warnings"] == nil || q["booking_url"] != nil || s["final_trip_cost_ready"] != false || s["route_cost"] == nil {
		t.Fatal("lost qualifiers")
	}
}

func TestCompactModePreservesRefusalAndStorageFailure(t *testing.T) {
	c := searchCapture{tool: "search_flights", category: sources.Flights, compact: true}
	content := []ContentBlock{{Type: "text", Text: "Alternative available"}}
	blocks, v := c.annotate(content, map[string]any{"success": false, "suggestions": []string{"other"}})
	if blocks[0].Text != content[0].Text || v.(map[string]any)["suggestions"] == nil {
		t.Fatal("lost refusal advice")
	}
	_, v = c.annotate(content, map[string]any{"success": true, "flights": []any{map[string]any{"booking_url": "https://example.com", "provider": "go2trip"}}})
	body := v.(map[string]any)
	if body["compact"] != nil || body["flights"].([]any)[0].(map[string]any)["booking_url"] == nil {
		t.Fatal("no self-contained fallback")
	}
}
