package mcp

import (
	"testing"

	"github.com/MikkoParkkola/trvl/internal/sources"
)

func TestFlightIntentSourceAliases(t *testing.T) {
	for _, name := range []string{"search_flights", "plan_flight_bundle", "search_dates", "find_interactive", "suggest_dates", "optimize_multi_city", "optimize_nested_rt", "optimize_trip_dates", "optimize_booking", "search_hidden_city"} {
		original := map[string]any{"sources": []string{"google"}}
		args, err := domainSourceArgs(name, original)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		chosen, err := sourceArgs(args, "")
		if err != nil || !sources.Allows(chosen, "google_flights") || sources.Allows(chosen, "google_hotels") {
			t.Errorf("%s chose %v (%v)", name, chosen, err)
		}
	}
}
