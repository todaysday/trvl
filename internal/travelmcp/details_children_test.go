package travelmcp

import (
	"context"
	"reflect"
	"testing"
)

// Check the actual JSON arguments at the MCP boundary. A typed nil []int in
// the parameter map is present in Go but becomes an invalid childAges:null
// on the PriceWin Booking.com endpoint.
func TestHotelDetailsChildAgesOnWire(t *testing.T) {
	for _, endpoint := range []struct{ source, tool, key string }{
		{"pricewin", "get_ota_hotel_detail", "childAges"},
		{"ghotels", "get_hotel_details", "child_ages"},
	} {
		for _, party := range []struct {
			name string
			ages any
			want []any
		}{
			{"adults", []int(nil), nil},
			{"empty", []any{}, nil},
			{"children", []int{0, 8}, []any{float64(0), float64(8)}},
			{"json_children", []any{float64(11)}, []any{float64(11)}},
		} {
			t.Run(endpoint.source+"/"+party.name, func(t *testing.T) {
				fixtureSource(t, endpoint.source, map[string]func(map[string]any) any{
					endpoint.tool: func(args map[string]any) any {
						got, present := args[endpoint.key]
						if len(party.want) == 0 {
							if present {
								t.Errorf("%s should be omitted for adults only, got %#v", endpoint.key, got)
							}
						} else if !reflect.DeepEqual(got, party.want) {
							t.Errorf("%s = %v, want %v", endpoint.key, got, party.want)
						}
						if endpoint.source == "ghotels" && args["children"] != float64(len(party.want)) {
							t.Errorf("children = %v, want %d", args["children"], len(party.want))
						}
						return map[string]any{"ok": true}
					},
				})
				params := map[string]any{"check_in": "2027-01-21", "check_out": "2027-01-25", "adults": 2, "rooms": 1, "children_ages": party.ages}
				if endpoint.source == "pricewin" {
					params["namespace"] = "booking"
					params["url"] = "https://booking.com/hotel/ph/example.html"
				} else {
					params["id"] = "ghotels-entity"
				}
				if _, err := Details(context.Background(), endpoint.source, "rooms", params); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func TestOpenBNBDetailsGuests(t *testing.T) {
	const listing = "https://www.airbnb.com/rooms/123?adults=4&children=1&pets=1&currency=EUR"
	for _, tc := range []struct {
		name         string
		params, want map[string]any
	}{
		{"static_by_id", map[string]any{"id": "123", "currency": "USD"},
			map[string]any{"id": "123", "currency": "USD"}},
		{"preserve_url_party", map[string]any{"url": listing, "currency": "USD"},
			map[string]any{"url": listing, "currency": "USD"}},
		{"explicit_party", map[string]any{"url": listing, "currency": "USD", "check_in": "2027-02-01", "check_out": "2027-02-04", "adults": 3, "children_ages": []int{4, 8}, "infants": 1, "pets": 0},
			map[string]any{"url": listing, "currency": "USD", "checkin": "2027-02-01", "checkout": "2027-02-04", "adults": float64(3), "children": float64(2), "infants": float64(1), "pets": float64(0)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixtureSource(t, "openbnb", map[string]func(map[string]any) any{
				"airbnb_listing_details": func(args map[string]any) any {
					if !reflect.DeepEqual(args, tc.want) {
						t.Errorf("listing arguments=%+v, want %+v", args, tc.want)
					}
					return map[string]any{"listingId": "123"}
				},
			})
			if _, err := Details(context.Background(), "openbnb", "rooms", tc.params); err != nil {
				t.Fatal(err)
			}
		})
	}
}
