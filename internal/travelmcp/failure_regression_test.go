package travelmcp

import (
	"context"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestPriceWinTerminalFailureRetainsEarlierRows(t *testing.T) {
	t.Run("hotels", func(t *testing.T) {
		fixtureSource(t, "pricewin", map[string]func(map[string]any) any{
			"search_hotels_live": func(map[string]any) any {
				return map[string]any{"sessionId": "s", "status": "processing", "hotels": []any{map[string]any{"name": "Earlier Hotel", "prices": map[string]any{"booking": map[string]any{"price": 200, "currency": "USD", "url": "https://booking.com/hotel/earlier"}}}}}
			},
			"poll_search_results": func(map[string]any) any {
				return map[string]any{"status": "failed", "hotels": []any{}}
			},
		})
		rows, status := SearchHotels(context.Background(), "pricewin", hotelRequest())
		if status.Status != models.StatusPartial || len(rows) != 1 || rows[0].Sources[0].Price != 200 {
			t.Fatalf("late failure lost earlier hotel offers: %#v %#v", rows, status)
		}
	})
	t.Run("flights", func(t *testing.T) {
		fixtureSource(t, "pricewin", map[string]func(map[string]any) any{
			"search_flights_live": func(map[string]any) any {
				return map[string]any{"sessionId": "s", "status": "processing", "outboundFlights": []any{map[string]any{"departure": map[string]any{"airport": "MNL", "date": "2027-01-21", "time": "10:00"}, "arrival": map[string]any{"airport": "CEB", "date": "2027-01-21", "time": "11:20"}, "price": 100, "currency": "USD"}}}
			},
			"poll_flight_results": func(map[string]any) any {
				return map[string]any{"status": "failed", "outboundFlights": []any{}}
			},
		})
		rows, status := SearchFlights(context.Background(), "pricewin", FlightRequest{Origin: "MNL", Destination: "CEB", Date: "2027-01-21", Adults: 2})
		if status.Status != models.StatusPartial || len(rows) != 1 || rows[0].Sources[0].Price != 100 || rows[0].Price != 50 {
			t.Fatalf("late failure lost earlier flight offers: %#v %#v", rows, status)
		}
	})
}

func TestVirailFailureRetainsPartialTrips(t *testing.T) {
	fixtureSource(t, "virail", map[string]func(map[string]any) any{"search_transport": func(map[string]any) any {
		return map[string]any{"status": "failed", "trips": []any{map[string]any{"id": "original-trip", "transport": []any{"train"}, "departureName": "Central", "arrivalName": "North", "price": 60, "currency": "USD", "transfers": 0}}}
	}})
	rows, status := SearchGround(context.Background(), "virail", GroundRequest{From: "Central", To: "North", Date: "2027-01-21", Adults: 2})
	if status.Status != models.StatusPartial || len(rows) != 1 || rows[0].Price != 30 || rows[0].Sources[0].Price != 60 {
		t.Fatalf("partial trip/party amount lost: %#v %#v", rows, status)
	}
}

func TestPriceWinAggregateIDIsNotAnAirbnbPropertyID(t *testing.T) {
	rows, err := mapPriceWinHotels(map[string]any{"hotels": []any{map[string]any{"id": "100", "name": "Condo", "prices": map[string]any{"airbnb": map[string]any{"id": "opaque-offer", "price": 200, "currency": "USD", "url": "https://price.win/redirect/opaque"}}}}}, hotelRequest())
	if err != nil || len(rows) != 1 {
		t.Fatalf("fixture parse: %#v %v", rows, err)
	}
	for _, ref := range rows[0].SourceRefs {
		if ref.Namespace == "airbnb" && ref.ID != "" {
			t.Fatalf("opaque aggregate or offer ID relabelled as Airbnb property: %#v", ref)
		}
	}
	listing := models.HotelResult{Name: "Condo", HotelID: "100", SourceRefs: []models.SourceRef{{Source: "openbnb", Namespace: "airbnb", ID: "100"}}}
	if merged := models.MergeHotelResults(rows, []models.HotelResult{listing}); len(merged) != 2 {
		t.Fatalf("unrelated listings falsely merged through opaque aggregate ID: %#v", merged)
	}
}

func TestGo2TripRejectsIncompleteOrWrongDateRoundTrips(t *testing.T) {
	direction := func(from, to, date string) map[string]any {
		return map[string]any{"flights": []any{map[string]any{"from": from, "to": to, "departure_local": date + "T10:00", "arrival_local": date + "T11:20"}}}
	}
	fixtureSource(t, "go2trip", map[string]func(map[string]any) any{"search_flights": func(map[string]any) any {
		return map[string]any{"flights": []any{
			map[string]any{"id": "missing-outbound", "inbound": direction("CEB", "MNL", "2027-01-25"), "price": 10, "currency": "GBP"},
			map[string]any{"id": "wrong-date", "outbound": direction("MNL", "CEB", "2027-01-22"), "inbound": direction("CEB", "MNL", "2027-01-25"), "price": 20, "currency": "GBP"},
			map[string]any{"id": "valid", "outbound": direction("MNL", "CEB", "2027-01-21"), "inbound": direction("CEB", "MNL", "2027-01-25"), "price": 300, "currency": "GBP", "pricing_details": []any{map[string]any{"passenger_type": "ADT", "total_price": 300}}},
		}}
	}})
	rows, status := SearchFlights(context.Background(), "go2trip", FlightRequest{Origin: "MNL", Destination: "CEB", Date: "2027-01-21", ReturnDate: "2027-01-25", Adults: 2})
	if status.Status != models.StatusPartial || len(rows) != 1 || rows[0].SourceRefs[0].ID != "valid" || rows[0].Price != 150 {
		t.Fatalf("invalid round trip survived or valid quote lost: %#v %#v", rows, status)
	}
	breakdown := rows[0].Sources[0].PassengerPrices
	if len(breakdown) != 1 || breakdown[0].PassengerType != "ADT" || breakdown[0].TotalPrice != 300 || breakdown[0].Currency != "GBP" {
		t.Fatalf("passenger-price breakdown lost: %#v", breakdown)
	}
}
