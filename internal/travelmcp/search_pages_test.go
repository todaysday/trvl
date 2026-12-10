package travelmcp

import (
	"context"
	"fmt"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestPriceWinShortHotelPagesAndPartyBudget(t *testing.T) {
	req := hotelRequest()
	req.Rooms = 2
	req.MinPrice, req.MaxPrice = 50, 100
	page := func(start, n int, more bool) any {
		var hotels []any
		for i := start; i < start+n; i++ {
			price := 400
			if i == 36 {
				price = 200
			}
			hotels = append(hotels, map[string]any{"name": fmt.Sprintf("Hotel %d", i+1), "prices": map[string]any{"agoda": map[string]any{"price": price, "currency": "USD"}}})
		}
		return map[string]any{"sessionId": "s", "status": "completed", "hotels": hotels, "hasMore": more}
	}
	fixtureSource(t, "pricewin", map[string]func(map[string]any) any{
		"search_hotels_live": func(args map[string]any) any {
			if args["rooms"] != float64(2) || args["priceMin"] != float64(200) || args["priceMax"] != float64(400) || args["priceCurrency"] != "USD" {
				t.Errorf("incorrect stay budget: %v", args)
			}
			return page(0, 18, true)
		},
		"poll_search_results": func(args map[string]any) any {
			switch args["offset"] {
			case float64(18):
				return page(18, 18, true)
			case float64(36):
				return page(36, 1, false)
			default:
				t.Errorf("skipped or repeated page: %v", args)
				return page(0, 0, false)
			}
		},
	})
	rows, st := SearchHotels(context.Background(), "pricewin", req)
	if st.Status != models.StatusOK || len(rows) != 37 {
		t.Fatalf("got %d rows, status %+v", len(rows), st)
	}
	h := rows[36]
	if h.Name != "Hotel 37" || h.Price != 200 || h.TotalPrice != 200 || h.NightlyPrice != 50 || h.PriceScope != "entire_party" || h.PriceDerived != "nightly_price" || h.Sources[0].NightlyPrice != 50 {
		t.Fatalf("last hotel: %+v", h)
	}
}

func TestPriceWinStalledPagesKeepUniqueHotelRows(t *testing.T) {
	for _, mode := range []string{"repeat", "empty"} {
		t.Run(mode, func(t *testing.T) {
			row := map[string]any{"name": "one"}
			page := func(rows ...any) any {
				return map[string]any{"sessionId": "s", "status": "completed", "hotels": rows, "hasMore": true}
			}
			fixtureSource(t, "pricewin", map[string]func(map[string]any) any{
				"search_hotels_live": func(map[string]any) any { return page(row) },
				"poll_search_results": func(args map[string]any) any {
					if args["offset"] != float64(1) {
						t.Errorf("unexpected page %v", args)
					}
					if mode == "empty" {
						return page([]any{}...)
					}
					return page(row)
				},
			})
			rows, st := SearchHotels(context.Background(), "pricewin", hotelRequest())
			if st.Status != models.StatusPartial || len(rows) != 1 {
				t.Fatalf("stalled page: %d rows, %+v", len(rows), st)
			}
		})
	}
}

func TestOpenBNBPageBudgetSortAndPricing(t *testing.T) {
	req := hotelRequest()
	req.Sort = "expensive"
	req.Superhost, req.InstantBook = true, true
	fixtureSource(t, "openbnb", map[string]func(map[string]any) any{"airbnb_search": func(args map[string]any) any {
		for k, v := range map[string]any{"sortBy": "nightly_price", "sortOrder": "desc", "maxPages": float64(5), "targetResults": float64(100), "superhost": true, "instantBook": true, "currency": "USD"} {
			if args[k] != v {
				t.Errorf("want %s=%v got %v", k, v, args)
			}
		}
		return map[string]any{"searchResults": []any{map[string]any{"id": "ID", "name": "Apartment", "pricing": map[string]any{"stayTotal": 220, "displayedNightlyRate": 50, "currency": "USD", "checkin": req.CheckIn, "checkout": req.CheckOut}, "availability": map[string]any{"matchType": "exact_dates"}}}, "autoPagination": map[string]any{"stopReason": "target_reached", "nextCursor": "next"}}
	}})
	rows, st := SearchHotels(context.Background(), "openbnb", req)
	if len(rows) != 1 || st.Status != models.StatusPartial {
		t.Fatalf("partial search: %+v %v", st, rows)
	}
	q := rows[0].Sources[0]
	if q.PriceScope != "entire_party" || q.PriceDerived != "" || q.NightlyPrice != 50 || q.TotalPrice != 220 {
		t.Fatalf("explicit amounts lost: %+v", q)
	}
}

func TestGHotelsRanksBeforeLimitAndPreservesRateUnits(t *testing.T) {
	req := hotelRequest()
	req.Sort, req.Limit, req.MinPrice, req.MaxPrice = "rating", 1, 10.5, 50.5
	fixtureSource(t, "ghotels", map[string]func(map[string]any) any{"search_hotels": func(args map[string]any) any {
		if cap, ok := args["max_results"]; !ok || cap != nil || args["sort_by"] != "HIGHEST_RATING" || args["currency"] != "USD" || args["price_min"] != float64(10) || args["price_max"] != float64(51) {
			t.Errorf("wire args: %+v", args)
		}
		return map[string]any{"results": []any{map[string]any{"name": "Hotel", "price": map[string]any{"amount": 45, "currency": "USD"}, "rooms": []any{map[string]any{"rates": []any{map[string]any{"provider": "Agoda", "price": 50, "currency": "USD"}}}}}}}
	}})
	rows, st := SearchHotels(context.Background(), "ghotels", req)
	if len(rows) != 1 || st.Status != models.StatusOK || len(rows[0].Sources) != 2 {
		t.Fatalf("bad search: %+v %v", st, rows)
	}
	lead, rate := rows[0].Sources[0], rows[0].Sources[1]
	if lead.NightlyPrice != 0 || lead.TotalPrice != 0 || rate.PriceScope != "per_room" || rate.NightlyPrice != 50 || rate.TotalPrice != 200 || rate.PriceDerived != "total_price" {
		t.Fatalf("rates: %+v %+v", lead, rate)
	}
}

func TestGo2TripDoesNotInventUSDFares(t *testing.T) {
	fixtureSource(t, "go2trip", map[string]func(map[string]any) any{"search_flights": func(args map[string]any) any {
		if _, ok := args["currency"]; ok || args["market"] != "uk" {
			t.Errorf("unsupported market/currency: %v", args)
		}
		leg := map[string]any{"flights": []any{map[string]any{"from": "MNL", "to": "CEB", "departure_local": "2027-01-21T10:00", "arrival_local": "2027-01-21T11:10", "flight_number": "PR100"}}}
		return map[string]any{"flights": []any{map[string]any{"price": 70, "outbound": leg}, map[string]any{"price": 0, "currency": "GBP", "outbound": leg}}}
	}})
	rows, st := SearchFlights(context.Background(), "go2trip", FlightRequest{Origin: "MNL", Destination: "CEB", Date: "2027-01-21"})
	if st.Status != models.StatusOK || len(rows) != 2 {
		t.Fatalf("got %d rows %+v", len(rows), st)
	}
	for _, row := range rows {
		if row.Currency == "USD" || row.Price != 0 || row.PriceProvenance != models.PriceUnavailable || row.Sources[0].Currency == "USD" {
			t.Errorf("invented USD fare: %+v", row)
		}
	}
}
