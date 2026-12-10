package travelmcp

import (
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestAirlineCodesAcrossFlightProviders(t *testing.T) {
	for _, test := range []struct{ code, number, want string }{
		{"", "PR 2841", "PR"}, {"", "5j-20", "5J"}, {"", "w6123A", "W6"}, {"PR", "2841", "PR"},
		{"PR", "5J720", "PR"}, {"", "2841", ""}, {"", "PAL2841", ""}, {"", "PR", ""}, {"Philippine Airlines", "", ""},
	} {
		if got := flightAirlineCode(test.code, test.number); got != test.want {
			t.Errorf("%q %q = %q, want %q", test.code, test.number, got, test.want)
		}
	}
	const d = "2027-02-09"
	prices, err := mapPriceWinFlights(map[string]any{"outboundFlights": []any{
		map[string]any{"flightNumber": "PR2841", "departure": map[string]any{"airport": "MNL", "time": "02:25", "date": d}, "arrival": map[string]any{"airport": "CEB", "time": "03:45", "date": d}, "agent": "Agoda", "price": 68, "currency": "USD"},
		map[string]any{"legs": []any{map[string]any{"flightNumber": "2841", "airlineCode": "pr", "departureAirport": "MNL", "arrivalAirport": "CEB", "departureDate": d, "departureTime": "02:25", "arrivalDate": d, "arrivalTime": "03:45"}}, "agent": "Booking.com", "price": 72, "currency": "USD"},
	}}, FlightRequest{Adults: 2})
	if err != nil || len(prices) != 2 {
		t.Fatalf("pricewin %v %+v", err, prices)
	}
	for _, row := range prices {
		if row.Legs[0].AirlineCode != "PR" || row.Sources[0].FlightLegs[0].AirlineCode != "PR" {
			t.Fatalf("missing airline code on row or quote: %+v", row)
		}
	}
	go2 := go2TripLegs(map[string]any{"flights": []any{map[string]any{"from": "MNL", "to": "CEB", "flight_number": "PR 2841", "departure_local": d + "T02:25", "arrival_local": d + "T03:45"}}}, "")
	if len(go2) != 1 || go2[0].AirlineCode != "PR" {
		t.Fatalf("Go2Trip carrier missing: %+v", go2)
	}
	rows := models.ResolveFlightSources(append(prices, models.FlightResult{Provider: "go2trip", Currency: "USD", Price: 38, Legs: go2}))
	if len(rows) != 1 || rows[0].Price != 34 || len(rows[0].Sources) != 3 {
		t.Fatalf("formats did not resolve to one flight: %+v", rows)
	}
}
