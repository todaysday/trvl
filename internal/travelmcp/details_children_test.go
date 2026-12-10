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
