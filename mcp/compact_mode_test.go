package mcp

import (
	"strconv"
	"strings"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func compactSectionRows(text, section string) []map[string]string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if line != "["+section+"]" || i+1 >= len(lines) {
			continue
		}
		keys := strings.Split(lines[i+1], "\t")
		var rows []map[string]string
		for _, line := range lines[i+2:] {
			if strings.HasPrefix(line, "[") {
				break
			}
			if line == "" {
				continue
			}
			values := strings.Split(line, "\t")
			row := map[string]string{}
			for n, key := range keys {
				if n < len(values) {
					row[key] = values[n]
				}
			}
			rows = append(rows, row)
		}
		return rows
	}
	return nil
}

func assertCompactLimits(t *testing.T, got groundCall) {
	t.Helper()
	if len([]byte(got.userText)) > 51_200 || strings.Count(got.userText, "\n")+1 > 2_000 {
		t.Errorf("compact text exceeds OpenCode bounds: %d bytes, %d lines", len([]byte(got.userText)), strings.Count(got.userText, "\n")+1)
	}
	assertSearchResultUnder200K(t, got)
}

func TestCompactModeRankAndSavedPages(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	rows := budgetHotelFixture(246, 1350)
	for i := range rows {
		rows[i].SourceRefs = []models.SourceRef{{Source: "openbnb", Namespace: "airbnb", ID: "12345"}}
		rows[i].BookingURL = "https://www.airbnb.com/rooms/12345?q=" + strings.Repeat("z", 1100)
		rows[i].PriceWarnings = []string{"unverified"}
	}
	hotelPrices := make(map[string]float64, len(rows))
	for _, row := range rows {
		hotelPrices[row.Name] = row.Price
	}
	stubHotelSearch(t, rows)
	normalCall := callGroundTool(t, "search_hotels", mergeArgs(budgetHotelArgs, map[string]any{"compact": false}))
	if replyBody(t, normalCall)["hotels"] == nil || strings.Contains(normalCall.userText, "Hotel 000") {
		t.Fatal("compact=false must return full structured rows with summary text")
	}
	args := mergeArgs(budgetHotelArgs, nil)
	delete(args, "compact")
	first := callGroundTool(t, "search_hotels", args)
	assertCompactLimits(t, first)
	body := replyBody(t, first)
	n := argInt(body, "count", 0)
	if n == 0 || body["hotels"] != nil {
		t.Fatalf("compact metadata/count: %v", body)
	}
	total := 0
	text := first.userText
	for page := 0; ; page++ {
		if body["compact"] != true || page > 10 {
			t.Fatalf("page %d lost compact mode", page)
		}
		for i, row := range compactSectionRows(text, "hotels") {
			price, found := hotelPrices[row["name"]]
			if !found || row["price"] != strconv.FormatFloat(price, 'f', -1, 64) || row["price_warnings"] == "" || row["description"] != "" || row["booking_url"] == "" || body["currency"] != "EUR" {
				t.Fatalf("row %d %v", total, row)
			}
			if i == 0 && total == 0 && row["detail_id"] == "" {
				t.Fatal("missing detail handle")
			}
			total++
		}
		token := argString(body, "next_page_token")
		if token == "" {
			break
		}
		next := callGroundTool(t, "travel", map[string]any{"intent": "search_page", "params": map[string]any{"page_token": token}})
		assertCompactLimits(t, next)
		body = replyBody(t, next)
		text = next.userText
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
	assertCompactLimits(t, c)
	b := replyBody(t, c)
	if b["compact"] != true || argInt(b, "count", 0) < 30 || b["flights"] != nil {
		t.Fatalf("compact flight metadata: %v", b)
	}
	flights := compactSectionRows(c.userText, "flights")
	if len(flights) < 30 || flights[0]["detail_id"] == "" || flights[0]["price"] == "" || !strings.Contains(c.userText, "[legs]") {
		t.Fatal("missing itinerary")
	}
	content, _ := renderSearchContent("search_flights", true, map[string]any{"count": 1, "flights": []any{map[string]any{"sources": []any{map[string]any{"warnings": []any{"mismatch"}, "charge_status": map[string]any{"taxes": "unknown"}, "booking_url": strings.Repeat("z", 400)}}, "final_trip_cost_ready": false, "route_cost": map[string]any{"passengers": 2}}}})
	flightRows := compactSectionRows(content[0].Text, "flights")
	sources := compactSectionRows(content[0].Text, "sources")
	if len(flightRows) != 1 || flightRows[0]["final_trip_cost_ready"] != "false" || flightRows[0]["route_cost_passengers"] != "2" || len(sources) != 1 || sources[0]["warnings"] != `["mismatch"]` || sources[0]["charge_status_taxes"] != "unknown" || len(sources[0]["booking_url"]) != 400 {
		t.Fatalf("lost qualifiers: %s", content[0].Text)
	}
}
