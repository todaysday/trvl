package mcp

import (
	"context"
	"strings"
	"testing"
)

func TestCompactDefaultAcrossSearchTools(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	s := NewServer()
	for _, tc := range []struct{ name, section string }{
		{"search_hotels", "hotels"}, {"search_accommodations", "offers"},
		{"search_flights", "flights"}, {"search_ground", "routes"}, {"search_cars", "offers"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			schema := s.toolDefs[tc.name].InputSchema
			if p := schema.Properties["compact"]; p.Type != "boolean" || p.Default != true {
				t.Fatalf("compact schema: %+v", p)
			}
			s.handlers[tc.name] = s.wrapHandler(tc.name, func(context.Context, map[string]any, ElicitFunc, SamplingFunc, ProgressFunc) ([]ContentBlock, any, error) {
				row := map[string]any{"name": "Selected", "booking_url": "https://example.com/offer", "price": 42, "currency": "USD", "price_warnings": []string{"provisional"}}
				return pointerContentBlocks("Selected"), map[string]any{"success": true, "count": 1, tc.section: []any{row}}, nil
			})
			for _, args := range []map[string]any{{}, {"compact": true}, {"compact": false}} {
				if stayBudgetTool(tc.name) {
					args["min_price"] = 0
					args["max_price"] = 100
				}
				msg, res, failed := callTool(t, s, tc.name, args)
				want := args["compact"] != false
				if failed || res["compact"] != want {
					t.Fatalf("%v: %v %s", args, res, msg)
				}
				var id string
				if want {
					rows := compactSectionRows(msg, tc.section)
					if res[tc.section] != nil || len(rows) != 1 || rows[0]["price"] != "42" || rows[0]["booking_url"] != "https://example.com/offer" || !strings.Contains(rows[0]["price_warnings"], "provisional") {
						t.Fatalf("compact rows: %s", msg)
					}
					id = rows[0]["detail_id"]
				} else {
					row := res[tc.section].([]any)[0].(map[string]any)
					if row["price"] != float64(42) || row["price_warnings"] == nil || row["booking_url"] != "https://example.com/offer" || strings.Contains(msg, "Selected") {
						t.Fatalf("full rows: %v %s", res, msg)
					}
					id = argString(row, "detail_id")
				}
				entry, ok := s.loadDetail(id)
				if !ok || entry["search_snapshot"].(map[string]any)["booking_url"] != "https://example.com/offer" {
					t.Fatalf("missing saved link for %v", args)
				}
			}
			for _, invalid := range []any{"false", nil} {
				msg, _, failed := callTool(t, s, tc.name, map[string]any{"compact": invalid, "min_price": 0, "max_price": 100})
				if !failed || !strings.Contains(msg, "compact") {
					t.Fatalf("accepted invalid compact=%v: %s", invalid, msg)
				}
			}
		})
	}
	for _, name := range []string{"search_hotel_by_name", "search_hotels_with_details"} {
		if _, ok := s.toolDefs[name].InputSchema.Properties["compact"]; ok {
			t.Errorf("%s should keep full details", name)
		}
	}
}

func TestCompactDefaultViaTravelKeepsPartialCooldown(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	s := NewServer()
	const retry = "2027-01-05T16:00:00Z"
	s.handlers["search_flights"] = s.wrapHandler("search_flights", func(context.Context, map[string]any, ElicitFunc, SamplingFunc, ProgressFunc) ([]ContentBlock, any, error) {
		status := map[string]any{"id": "outbound:google_flights", "status": "partial", "retry_at": retry, "retry_after_seconds": 39, "cooldown_scope": "google_shared"}
		return pointerContentBlocks("Partial results."), map[string]any{"success": true, "count": 1, "provider_statuses": []any{status, map[string]any{"id": "inbound:google_flights", "retry_at": retry}}, "flights": []any{map[string]any{"price": 49, "currency": "USD"}}}, nil
	})
	args := map[string]any{"origin": "MNL", "destination": "CEB", "departure_date": "2027-01-10"}
	msg, res, failed := callTool(t, s, "travel", map[string]any{"intent": "search_flights", "params": args})
	body, ok := res["result"].(map[string]any)
	if failed || !ok || body["compact"] != true || !strings.Contains(msg, retry) {
		t.Fatalf("missing compact summary: %s %v", msg, res)
	}
	status := body["provider_statuses"].([]any)[0].(map[string]any)
	if status["retry_at"] != retry || status["retry_after_seconds"] != float64(39) || status["cooldown_scope"] != "google_shared" {
		t.Fatalf("missing cooldown: %+v", status)
	}
}
