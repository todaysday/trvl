package hotels

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

func TestGooglePropertyDetailsNoRediscovery(t *testing.T) {
	entity := buildFakeDetailPage([]any{
		[]any{"Popular", []any{[]any{"Free WiFi"}, []any{"Pool"}, []any{"Breakfast included"}}},
		[]any{nil, "Vienna", "0x476d079b259d2a7f:0x0"},
	}) + strings.Repeat(" ", 500)
	var pages, prices atomic.Int32
	reply := emptyPriceRPC(t)
	agoda := roomLookupWorld(t, googleRoutes{
		entity: func(w http.ResponseWriter, r *http.Request) {
			pages.Add(1)
			if !strings.HasSuffix(r.URL.Path, sacherPlaceIDRooms) {
				t.Errorf("wrong entity %s", r.URL.Path)
			}
			_, _ = w.Write([]byte(entity))
		},
		prices: func(w http.ResponseWriter, r *http.Request) { prices.Add(1); reply(w, r) },
		search: func(w http.ResponseWriter, r *http.Request) {
			t.Errorf("unexpected search %s", r.URL.Path)
			http.NotFound(w, r)
		},
	}, false)
	details, err := GooglePropertyDetails(context.Background(), HotelPriceOpts{
		HotelID: sacherPlaceIDRooms, CheckIn: lookupCheckIn, CheckOut: lookupCheckOut, Currency: "USD", Guests: 2, Location: "Vienna",
	})
	if err != nil || pages.Load() != 1 || prices.Load() != 1 || agoda() != 0 || details["amenities"] == nil || details["prices_status"] != "unavailable" {
		t.Fatalf("entity=%d prices=%d agoda=%d details=%+v err=%v", pages.Load(), prices.Load(), agoda(), details, err)
	}
}
