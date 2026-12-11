package travelmcp

import (
	"context"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestPriceWinSearchNameAndArea(t *testing.T) {
	for _, tc := range []struct{ name, hotel, area string }{
		{"city only", "", ""},
		{"name only", "Hotel A", ""},
		{"area only", "", "Intramuros"},
		{"combined", "Hotel A", "Intramuros"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixtureSource(t, "pricewin", map[string]func(map[string]any) any{
				"search_hotels_live": func(args map[string]any) any {
					if args["city"] != "Manila" || args["priceCurrency"] != "USD" || args["priceMax"] != float64(400) {
						t.Errorf("city or total budget changed: %#v", args)
					}
					for k, want := range map[string]string{"hotelName": tc.hotel, "area": tc.area} {
						if got, sent := args[k]; sent != (want != "") || sent && got != want {
							t.Errorf("got %s=%#v (sent=%v), want %q when nonempty", k, got, sent, want)
						}
					}
					return map[string]any{"status": "completed", "hotels": []any{map[string]any{
						"name": "Hotel A", "prices": map[string]any{"agoda": map[string]any{"price": 200, "currency": "USD", "url": "https://agoda.com/offer"}},
					}}}
				},
			})
			req := hotelRequest()
			req.HotelName, req.Area = " "+tc.hotel+" ", tc.area
			req.MaxPrice = 100
			rows, st := SearchHotels(context.Background(), "pricewin", req)
			if st.Status != models.StatusOK || len(rows) != 1 {
				t.Fatalf("status=%+v rows=%v", st, rows)
			}
		})
	}
}
