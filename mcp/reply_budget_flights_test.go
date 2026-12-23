package mcp

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/flights"
	"github.com/MikkoParkkola/trvl/internal/models"
)

// These contracts cover full rows, including links and the optional JSON copy.
var budgetFlightArgs = map[string]any{"compact": false, "origin": "HEL", "destination": "VIE", "departure_date": "2027-03-10"}

func budgetFlightURL(i int) string { return fmt.Sprintf("https://flights.example/f%03d", i) }

// budgetFlightFixture returns n one-stop flights sorted cheapest first; the
// last (priciest) one is the only nonstop, so a naive tail cut would drop the
// "Nonstop options from" flight the summary names.
func budgetFlightFixture(n, pad int) []models.FlightResult {
	rows := make([]models.FlightResult, n)
	for i := range rows {
		rows[i] = models.FlightResult{
			Price:      float64(100 + i),
			Currency:   "EUR",
			Stops:      1,
			Provider:   "google_flights",
			BookingURL: budgetFlightURL(i) + "?pad=" + strings.Repeat("p", pad),
			Legs: []models.FlightLeg{{
				DepartureAirport: models.AirportInfo{Code: "HEL"},
				ArrivalAirport:   models.AirportInfo{Code: "VIE"},
				Airline:          "Test Air",
				AirlineCode:      "ZZ",
			}},
		}
	}
	rows[n-1].Stops = 0
	return rows
}

func stubFlightSearch(t *testing.T, rows []models.FlightResult) {
	t.Helper()
	orig := dispatchFlightSearchFunc
	t.Cleanup(func() { dispatchFlightSearchFunc = orig })
	dispatchFlightSearchFunc = func(context.Context, map[string]any, string, string, string, flights.SearchOptions) (*models.FlightSearchResult, error) {
		cp := slices.Clone(rows)
		return &models.FlightSearchResult{Success: true, Count: len(cp), TripType: "one_way", Flights: cp}, nil
	}
}

// flightKeys strips the padding so rows compare by identity.
func flightKeys(body map[string]any) []string {
	urls := rowNames(body, "flights", "booking_url")
	for i, u := range urls {
		urls[i], _, _ = strings.Cut(u, "?")
	}
	return urls
}

func TestReplyBudgetSearchFlights(t *testing.T) {
	stubFlightSearch(t, budgetFlightFixture(200, 1000))
	for _, via := range []string{"search_flights", "travel"} {
		t.Run(via, func(t *testing.T) {
			var got groundCall
			if via == "travel" {
				got = callGroundTool(t, "travel", map[string]any{"intent": "search_flights", "params": budgetFlightArgs})
			} else {
				got = callGroundTool(t, "search_flights", budgetFlightArgs)
			}
			if got.isError {
				t.Fatalf("isError: %s", got.errText)
			}
			if got.size > 200_000 {
				t.Fatalf("tools/call result = %d bytes, want at most 200000", got.size)
			}
			body := replyBody(t, got)
			keys := flightKeys(body)
			if len(keys) == 0 || len(keys) >= 200 {
				t.Fatalf("flights shown = %d, want a cut between 1 and 199", len(keys))
			}
			if c := bodyInt(body, "count"); c != len(keys) {
				t.Errorf("count = %d, want the %d rows in this response", c, len(keys))
			}
			if more, ok := body["next_page_token"].(string); len(keys) < 200 && (!ok || more == "") {
				t.Errorf("partial first page has no continuation token: %#v", body)
			}
			if got.userText == "" || strings.Contains(got.userText, budgetFlightURL(0)) || strings.Contains(got.userText, "50 KB") {
				t.Errorf("full-mode summary should be brief and omit card rows and old budget wording:\n%s", got.userText)
			}
		})
	}
}

func TestReplyBudgetFlightsUnderBudgetUnchanged(t *testing.T) {
	stubFlightSearch(t, budgetFlightFixture(5, 100))
	got := callGroundTool(t, "search_flights", budgetFlightArgs)
	if got.isError {
		t.Fatalf("isError: %s", got.errText)
	}
	if _, ok := got.structured["budget_omitted"]; ok {
		t.Errorf("budget_omitted present on an under-budget reply")
	}
	if c := bodyInt(got.structured, "count"); c != 5 {
		t.Errorf("count = %d, want 5", c)
	}
	if got.userText == "" || strings.Contains(got.userText, budgetFlightURL(0)) || strings.Contains(got.userText, "50 KB") {
		t.Errorf("under-budget summary changed:\n%s", got.userText)
	}
	want := []string{budgetFlightURL(0), budgetFlightURL(1), budgetFlightURL(2), budgetFlightURL(3), budgetFlightURL(4)}
	if keys := flightKeys(got.structured); !slices.Equal(keys, want) {
		t.Errorf("under-budget flights = %v, want all five in search order", keys)
	}
}

func TestReplyBudgetFlightsFloor(t *testing.T) {
	stubFlightSearch(t, budgetFlightFixture(200, 20_000))
	got := callGroundTool(t, "search_flights", budgetFlightArgs)
	if got.isError {
		t.Fatalf("isError: %s", got.errText)
	}
	if got.size > 200_000 || got.userText == "" {
		t.Errorf("large-card reply = %d bytes, summary %q", got.size, got.userText)
	}
}

func TestReplyBudgetFlightsFloorOverBudget(t *testing.T) {
	stubFlightSearch(t, budgetFlightFixture(10, 30_000))
	got := callGroundTool(t, "search_flights", budgetFlightArgs)
	if got.size > 200_000 {
		t.Errorf("floor reply = %d bytes, want at most 200000", got.size)
	}
}
