package hotels

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/batchexec"
	"github.com/MikkoParkkola/trvl/internal/serpapi"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

func TestGoogleRoomPartyAcrossPriceAndSearchFallbacks(t *testing.T) {
	var priceLog requestLog
	var searchCalls atomic.Int32
	var wantRooms string
	checkSearch := func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("adults") != "3" || q.Get("rooms") != wantRooms || q.Get("children") != "2" || q.Get("children_ages") != "0,13" {
			t.Errorf("search party = %v, expected 3 adults, two children and %s room(s)", q, wantRooms)
		}
		searchCalls.Add(1)
		noSacherPage(w, r)
	}
	checkEntity := func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("ts") == "" || q.Get("curr") != "USD" || q.Get("dates") != "2099-07-01,2099-07-03" ||
			q.Get("adults") != "3" || q.Get("rooms") != wantRooms || q.Get("children_ages") != "0,13" {
			t.Errorf("entity page lost the requested stay: %v", q)
		}
		shortEntity(w, r)
	}
	roomLookupWorld(t, googleRoutes{checkEntity, priceLog.handler().ServeHTTP, checkSearch}, false)
	ctx, _ := sources.With(context.Background(), []string{"google_hotels"})
	opts := RoomSearchOptions{HotelID: sacherPlaceIDRooms, Location: "Vienna", CheckIn: "2099-07-01", CheckOut: "2099-07-03", Currency: "USD", Guests: 5, ChildrenAges: []int{0, 13}, Rooms: 1}
	wantRooms = "1"
	if _, err := GetRoomAvailabilityWithOpts(ctx, opts); err != nil {
		t.Fatal(err)
	}
	want := "f.req=" + batchexec.BuildHotelPricePayloadWithOccupancy(opts.HotelID, [3]int{2099, 7, 1}, [3]int{2099, 7, 3}, "USD", 3, opts.ChildrenAges)
	if !priceLog.sawBody(want) || searchCalls.Load() == 0 {
		t.Fatalf("partner price RPC or fallback missing, requests %v, fallback calls %d", priceLog.bodies, searchCalls.Load())
	}
	searchCalls.Store(0)
	opts.Rooms = 2
	wantRooms = "2"
	if _, err := GetRoomAvailabilityWithOpts(ctx, opts); err != nil {
		t.Fatal(err)
	}
	priceLog.mu.Lock()
	defer priceLog.mu.Unlock()
	if len(priceLog.bodies) != 1 || searchCalls.Load() == 0 {
		t.Fatalf("multi-room lookup must skip the single-room RPC, got requests %v, fallback calls %d", priceLog.bodies, searchCalls.Load())
	}
}

func TestGooglePriceFallbackPartyAndSourceScope(t *testing.T) {
	oldKey, oldPlace, oldSearch := serpapiAPIKeyFunc, serpapiResolveGoogleMapsPlaceFunc, serpapiSearchHotelsFunc
	t.Cleanup(func() {
		serpapiAPIKeyFunc, serpapiResolveGoogleMapsPlaceFunc, serpapiSearchHotelsFunc = oldKey, oldPlace, oldSearch
	})
	calls := 0
	serpapiAPIKeyFunc = func() string { return "test" }
	serpapiResolveGoogleMapsPlaceFunc = func(context.Context, string) (*serpapi.MapsPlace, error) { return nil, nil }
	serpapiSearchHotelsFunc = func(_ context.Context, opts serpapi.SearchOptions) (*serpapi.Response, error) {
		calls++
		if opts.Adults != 3 || !slices.Equal(opts.ChildrenAges, []int{5, 9}) {
			t.Errorf("SerpAPI party = %+v", opts)
		}
		return nil, nil
	}
	plain := context.Background()
	scoped, _ := sources.With(plain, []string{"google_hotels"})
	price := HotelPriceOpts{Location: "Vienna", Guests: 3, ChildrenAges: []int{5, 9}}
	rooms := RoomSearchOptions{Location: price.Location, Guests: 5, ChildrenAges: price.ChildrenAges, Rooms: 1}
	trySerpAPIPriceFallback(scoped, price)
	trySerpAPIRoomFallback(scoped, rooms)
	if calls != 0 {
		t.Fatalf("Google-only lookup reached SerpAPI %d times", calls)
	}
	trySerpAPIPriceFallback(plain, price)
	trySerpAPIRoomFallback(plain, rooms)
	rooms.Rooms = 2
	trySerpAPIRoomFallback(plain, rooms)
	if calls != 2 {
		t.Fatalf("expected only two single-room requests, got %d", calls)
	}
}

func TestRoomPartyBookingEnrichment(t *testing.T) {
	ctx, _ := sources.With(context.Background(), []string{"booking"})
	oldLookup := FetchBookingRoomsForStay
	t.Cleanup(func() { FetchBookingRoomsForStay = oldLookup })
	var got BookingRoomRequest
	FetchBookingRoomsForStay = func(_ context.Context, req BookingRoomRequest) ([]RoomType, error) { got = req; return nil, nil }
	req := bookingStayRequestForTest()
	o := RoomSearchOptions{HotelID: "/g/abc", BookingURL: req.URL, CheckIn: req.CheckIn, CheckOut: req.CheckOut, Guests: req.Adults + len(req.ChildrenAges), ChildrenAges: req.ChildrenAges, Rooms: 2, Currency: "EUR"}
	if _, err := GetRoomAvailabilityWithOpts(ctx, o); err != nil {
		t.Fatal(err)
	}
	link, err := buildBookingStayURL(got)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(link)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if q.Get("group_adults") != "3" || q.Get("no_rooms") != "2" || q.Get("selected_currency") != "EUR" || !slices.Equal(q["age"], []string{"5", "5", "12"}) {
		t.Errorf("booking stay parameters = %v", q)
	}
}
