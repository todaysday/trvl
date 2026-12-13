package mcp

import (
	"testing"
)

func TestFlightFirstResultAndReplyBudgetRespectExplicitSort(t *testing.T) {
	rows := budgetFlightFixture(200, 1000)
	for i := range rows {
		rows[i].Duration = 300 - i
	}
	stubFlightSearch(t, rows)
	for _, first := range []bool{true, false} {
		args := map[string]any{"origin": "HEL", "destination": "VIE", "departure_date": "2027-03-10", "sort_by": "duration", "first_result": first, "compact": false}
		got := callGroundTool(t, "search_flights", args)
		if got.isError {
			t.Fatalf("error: %s", got.errText)
		}
		keys := flightKeys(replyBody(t, got))
		if len(keys) == 0 || first && len(keys) != 1 || !first && len(keys) == 200 {
			t.Fatalf("wrong result count: %d", len(keys))
		}
		for i, k := range keys {
			if k != budgetFlightURL(199-i) {
				t.Fatalf("wrong result at %d: %s", i, k)
			}
		}
	}
}
