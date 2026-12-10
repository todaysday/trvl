package travelmcp

import (
	"context"
	"reflect"
	"testing"
	"time"
)

func TestPriceWinPropertyReadsOnWire(t *testing.T) {
	in, out := time.Now().AddDate(0, 0, 20).Format(time.DateOnly), time.Now().AddDate(0, 0, 23).Format(time.DateOnly)
	const link = "https://www.agoda.com/grand-hotel/hotel/da-nang-vn.html?adults=3"
	for _, tc := range []struct {
		kind, tool   string
		params, want map[string]any
	}{
		{"info", "get_hotel_info",
			map[string]any{"namespace": "opentravel", "id": "h", "adults": 2, "rooms": 1, "currency": "USD"},
			map[string]any{"propertyId": "h"}},
		{"cancellation_policy", "get_cancellation_policy",
			map[string]any{"namespace": "OpenTravel", "id": "h", "rate_plan_id": "r", "check_in": in, "check_out": out, "adults": 2},
			map[string]any{"propertyId": "h", "ratePlanId": "r", "checkInDate": in}},
		{"compare_link", "compare_hotel_link",
			map[string]any{"url": link, "check_in": in, "check_out": out, "adults": 3, "children_ages": []int{0, 8}, "currency": "USD"},
			map[string]any{"url": link, "checkIn": in, "checkOut": out, "adults": float64(3), "childAges": []any{float64(0), float64(8)}}},
		{"compare_link", "compare_hotel_link",
			map[string]any{"url": link, "check_in": in, "check_out": out, "children_ages": []int(nil)},
			map[string]any{"url": link, "checkIn": in, "checkOut": out}},
		{"rooms", "get_hotel_detail",
			map[string]any{"namespace": "opentravel", "id": "h", "check_in": in, "check_out": out, "adults": 2, "children_ages": []int{3}},
			map[string]any{"propertyId": "h", "checkIn": in, "checkOut": out, "adults": float64(2), "children": float64(1)}},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			fixtureSource(t, "pricewin", map[string]func(map[string]any) any{
				tc.tool: func(args map[string]any) any {
					if !reflect.DeepEqual(args, tc.want) {
						t.Errorf("arguments=%+v, want %+v", args, tc.want)
					}
					return map[string]any{"original": true}
				},
			})
			r, err := Details(context.Background(), "pricewin", tc.kind, tc.params)
			if err != nil || !reflect.DeepEqual(r, map[string]any{"original": true}) {
				t.Fatalf("got %+v, %v", r, err)
			}
		})
	}
}

func TestPriceWinComparisonURLs(t *testing.T) {
	for _, link := range []string{"https://www.booking.com/Share-abc", "https://www.agoda.com/hotel/a", "https://traveloka.com/a", "https://au.trip.com/a", "https://hotels.com/a", "https://www.airbnb.com/rooms/777"} {
		if !PriceWinComparisonURL(link) {
			t.Errorf("rejected %s", link)
		}
	}
	for _, link := range []string{"https://booking.com", "http://booking.com/a", "https://booking.com.example.org/a", "https://evilbooking.com/a", "https://user@trip.com/h", "https://agoda.com:123/h", "https://127.0.0.1/a", "https://trip.com/hello https://example.org/a"} {
		if PriceWinComparisonURL(link) {
			t.Errorf("accepted %s", link)
		}
	}
}
