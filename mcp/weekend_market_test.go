package mcp

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/trip"
)

func TestWeekendSummaryDisplaysMarketCurrency(t *testing.T) {
	data := trip.WeekendResult{Success: true, Origin: "MNL", Count: 1, Nights: 3, Month: "January 2027", Destinations: []trip.WeekendDestination{{Destination: "Tokyo", AirportCode: "HND", Currency: "PHP", Total: 15200, FlightPrice: 8000, HotelPrice: 7200, HotelNightlyPrice: 2400}}}
	summary := weekendSummary(&data)
	if !strings.Contains(summary, "PHP 15200") || strings.Contains(summary, "EUR") || !strings.Contains(summary, "7200") {
		t.Fatal(summary)
	}
	raw, err := json.Marshal(weekendGetawayOutputSchema())
	if err != nil || strings.Contains(string(raw), "total_estimate") || !strings.Contains(string(raw), "hotel_nightly_price") {
		t.Fatalf("misleading schema %s: %v", raw, err)
	}
}
