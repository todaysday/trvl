package hotels

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/sources"
)

func bookingStayRequestForTest() BookingRoomRequest {
	in := time.Now().UTC().AddDate(0, 0, 20)
	return BookingRoomRequest{URL: "https://www.booking.com/hotel/ph/example.html?group_adults=1&age=17#old", CheckIn: in.Format("2006-01-02"), CheckOut: in.AddDate(0, 0, 3).Format("2006-01-02"), Adults: 3, Rooms: 2, ChildrenAges: []int{5, 5, 12}}
}

func TestBookingStayLookupSendsPartyOnceAndKeepsSourceCurrency(t *testing.T) {
	var requests int
	req := bookingStayRequestForTest()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		q := r.URL.Query()
		if q.Get("group_adults") != "3" || q.Get("no_rooms") != "2" || q.Get("group_children") != "3" || !reflect.DeepEqual(q["age"], []string{"5", "5", "12"}) || q.Get("selected_currency") != "USD" || q.Get("checkin") != req.CheckIn || q.Get("checkout") != req.CheckOut {
			t.Errorf("lost stay criteria: %v", q)
		}
		fmt.Fprint(w, `<html><script type="application/ld+json">{"@type":"Hotel","name":"Example","makesOffer":[{"name":"Suite","priceSpecification":{"price":250,"priceCurrency":"EUR"}},{"name":"Unknown currency room","priceSpecification":{"price":200}}]}</script></html>`)
	}))
	defer srv.Close()
	allowLocalBookingHost(t)
	req.URL = srv.URL + "/hotel/ph/example.html?group_adults=1&selected_currency=PHP#old"
	rows, err := defaultFetchBookingRoomsForStay(context.Background(), req)
	if err != nil || requests != 1 || len(rows) != 2 {
		t.Fatalf("lookup: requests=%d rows=%+v err=%v", requests, rows, err)
	}
	if rows[0].Currency != "EUR" || rows[1].Currency != "" {
		t.Fatalf("requested USD was substituted for source currency: %+v", rows)
	}
	u, _ := url.Parse(rows[0].ProviderURL)
	if u.Fragment != "" || u.Query().Get("group_adults") != "3" {
		t.Fatalf("booking link lost corrected stay: %s", rows[0].ProviderURL)
	}
}

func TestBookingStayRejectsInvalidCriteriaBeforeFetch(t *testing.T) {
	for _, mutate := range []func(*BookingRoomRequest){
		func(r *BookingRoomRequest) { r.Adults = 0 },
		func(r *BookingRoomRequest) { r.Rooms = 0 },
		func(r *BookingRoomRequest) { r.ChildrenAges = []int{18} },
		func(r *BookingRoomRequest) { r.ChildrenAges = []int{-1} },
		func(r *BookingRoomRequest) { r.CheckOut = r.CheckIn },
		func(r *BookingRoomRequest) { r.URL = "https://example.com/hotel/ph/example.html" },
	} {
		r := bookingStayRequestForTest()
		mutate(&r)
		if _, err := buildBookingStayURL(r); err == nil {
			t.Errorf("accepted invalid request: %+v", r)
		}
	}
	ctx, _ := sources.With(context.Background(), []string{"agoda"})
	if _, err := defaultFetchBookingRoomsForStay(ctx, bookingStayRequestForTest()); err == nil {
		t.Fatal("ignored source selection")
	}
}
