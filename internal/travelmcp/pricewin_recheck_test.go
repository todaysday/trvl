package travelmcp

import (
	"context"
	"errors"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

const pwRecheckLink = "https://www.price.win/go/test-abc_1"

func TestPriceWinHotelRecheck(t *testing.T) {
	req := hotelRequest()
	req.ChildrenAges = []int{6}
	ref := models.SourceRef{Source: "pricewin", Namespace: "agoda", URL: pwRecheckLink}
	original := models.HotelResult{Name: "Grand", Address: "1 Road", SourceRefs: []models.SourceRef{ref}, Sources: models.HotelSources{{
		Provider: "pricewin", Seller: "agoda", BookingURL: pwRecheckLink, RateID: "wanted", Currency: "USD",
	}}}
	for _, tc := range []struct{ label, status string }{
		{"match", "matched"}, {"cache", "provider_cached"}, {"supplier changed", "seller_missing"}, {"rate changed", "seller_missing"},
		{"party changed", "party_mismatch"}, {"date changed", "stay_mismatch"}, {"same name wrong address", "not_found"},
		{"two matches", "ambiguous"}, {"missing price", "seller_missing"}, {"failed snapshot", "error"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			offer := map[string]any{"price": 150, "currency": "USD", "rateId": "wanted", "url": pwRecheckLink}
			prices := map[string]any{"agoda": offer, "booking": map[string]any{"price": 40, "currency": "USD", "url": "https://www.price.win/go/unrelated"}}
			row := map[string]any{"name": "Grand", "location": "1 Road", "prices": prices}
			party := map[string]any{"adults": 2, "rooms": 1, "childAges": []any{6}, "priceBasis": "whole_stay_all_rooms"}
			m := map[string]any{"status": "completed", "city": req.Location, "checkIn": req.CheckIn, "checkOut": req.CheckOut, "comparisonContext": party, "hotels": []any{row}}
			switch tc.label {
			case "supplier changed":
				delete(prices, "agoda")
			case "rate changed":
				offer["rateId"] = "different"
			case "party changed":
				party["childAges"] = []any{8}
			case "date changed":
				m["checkIn"] = "2027-01-22"
			case "same name wrong address":
				row["location"] = "2 Road"
			case "two matches":
				m["hotels"] = []any{row, row}
			case "missing price":
				offer["price"] = 0
			case "failed snapshot":
				m["status"] = "failed"
			}
			fixtureSource(t, "pricewin", map[string]func(map[string]any) any{
				"search_hotels_live": func(a map[string]any) any {
					if a["hotelName"] != "Grand" || a["city"] != req.Location || a["children"] != float64(1) || array(a["childAges"])[0] != float64(6) {
						t.Errorf("lost hotel context: %v", a)
					}
					return map[string]any{"sessionId": "s", "cached": tc.label == "cache"}
				},
				"poll_search_results": func(a map[string]any) any {
					if a["hotelName"] != "Grand" || a["sessionId"] != "s" || a["nights"] != float64(4) {
						t.Errorf("lost named lookup: %v", a)
					}
					return m
				},
			})
			got, err := RecheckPriceWinHotel(context.Background(), original, req)
			if tc.status == "error" {
				if err == nil || got != nil {
					t.Fatalf("used failed snapshot: %v", got)
				}
				return
			}
			if err != nil || got["price_verified"] != false || got["recheck_status"] != tc.status {
				t.Fatalf("status: %v err=%v", got, err)
			}
			quotes, _ := got["seller_quotes"].([]models.PriceSource)
			if tc.status == "matched" || tc.status == "provider_cached" {
				if len(quotes) != 1 || quotes[0].Price != 150 || quotes[0].Seller != "agoda" || quotes[0].PriceScope != "entire_party" || got["room_rate_verified"] != false {
					t.Fatalf("wrong quote: %v", got)
				}
				if tc.status == "provider_cached" && (quotes[0].Freshness == "live" || quotes[0].Provenance == models.PriceLive) {
					t.Fatal("cached price marked live")
				}
			} else if len(quotes) > 0 {
				t.Fatalf("substituted quote: %v", got)
			}
		})
	}
}

func TestPriceWinFlightRecheck(t *testing.T) {
	for _, tc := range []struct{ label, status string }{
		{"match", "matched"}, {"flight changed", "not_found"}, {"departure changed", "not_found"}, {"currency changed", "not_found"},
		{"party changed", "trip_mismatch"}, {"seller changed", "not_found"}, {"bag changed", "not_found"}, {"multiple fares", "ambiguous"},
		{"incomplete segments", "unsupported"}, {"split ticket", "unsupported"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			offer := map[string]any{"agent": "Agoda", "price": 180, "currency": "USD", "bookingUrl": pwRecheckLink, "checkedBagsIncluded": 1}
			dep := map[string]any{"airport": "MNL", "date": "2027-01-21", "time": "10:00"}
			row := map[string]any{"flightNumber": "PR123", "departure": dep, "arrival": map[string]any{"airport": "CEB", "date": "2027-01-21", "time": "11:00"}, "offers": []any{offer}}
			m := map[string]any{"status": "completed", "cached": false, "origin": "MNL", "destination": "CEB", "tripType": "one_way", "departureDate": "2027-01-21", "adults": 2, "cabin": "economy", "outboundFlights": []any{row}}
			flights, err := mapPriceWinFlights(m, FlightRequest{Adults: 2, CabinClass: "economy"})
			if err != nil || len(flights) != 1 {
				t.Fatal(err)
			}
			f := flights[0]
			offer["price"] = 196
			switch tc.label {
			case "flight changed":
				row["flightNumber"] = "PR456"
			case "departure changed":
				dep["time"] = "10:05"
			case "currency changed":
				offer["currency"] = "PHP"
			case "party changed":
				m["adults"] = 1
			case "seller changed":
				offer["agent"] = "Booking"
			case "bag changed":
				offer["checkedBagsIncluded"] = 0
			case "multiple fares":
				offer["bookingUrl"] = pwRecheckLink + "new"
				row["offers"] = []any{offer, offer}
			case "incomplete segments":
				f.Stops = 1
			case "split ticket":
				f.FareType = models.FareSplitTickets
			}
			fixtureSource(t, "pricewin", map[string]func(map[string]any) any{"search_flights_live": func(a map[string]any) any {
				if tc.status == "unsupported" || a["origin"] != "MNL" || a["destination"] != "CEB" || a["adults"] != float64(2) || a["departureDate"] != "2027-01-21" || a["cabin"] != "economy" {
					t.Errorf("unexpected request: %v", a)
				}
				return m
			}})
			got, err := RecheckPriceWinFlight(context.Background(), f)
			if tc.status == "unsupported" {
				if !errors.Is(err, ErrUnsupported) {
					t.Fatalf("expected unsupported: %v %v", got, err)
				}
				return
			}
			if err != nil || got["price_verified"] != false || got["recheck_status"] != tc.status {
				t.Fatalf("status: %v err=%v", got, err)
			}
			quotes, _ := got["seller_quotes"].([]models.PriceSource)
			if tc.status == "matched" {
				if len(quotes) != 1 || quotes[0].Price != 196 || quotes[0].PriceBasis != "group_total" || got["fare_checked"] != true || got["availability_checked"] != false {
					t.Fatalf("wrong party fare: %v", got)
				}
			} else if len(quotes) > 0 || got["fare_checked"] == true {
				t.Fatalf("substituted fare: %v", got)
			}
		})
	}
}
