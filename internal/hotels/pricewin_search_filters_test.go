package hotels

import "testing"

func TestPriceWinBridgeNameAndArea(t *testing.T) {
	keys := map[string]bool{}
	for _, opts := range []HotelSearchOptions{
		{}, {HotelName: "The Hoxton"}, {Area: "Shoreditch"},
		{HotelName: "The Hoxton", Area: "Shoreditch"},
	} {
		opts.Sources = []string{"pricewin"}
		req := bridgeHotelRequest("London", opts)
		if req.Location != "London" || req.HotelName != opts.HotelName || req.Area != opts.Area {
			t.Fatalf("lost search scope: %+v", req)
		}
		key := hotelSearchKey("London", opts)
		if keys[key] {
			t.Fatalf("search reused another hotel's or area's key: %+v", opts)
		}
		keys[key] = true
	}
}
