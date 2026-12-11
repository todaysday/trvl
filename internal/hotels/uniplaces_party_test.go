package hotels

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
)

func TestUniplacesEmbeddedOffersFilterGuestsAndRoomType(t *testing.T) {
	const page = `<script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"offers":{
		"meta":{"total_found":5009},"data":[
		{"id":"1","attributes":{"accommodation_offer":{"max_guests":1,"price":{"amount":40000,"currency_code":"EUR"}},"property":{"type":"apartment","rent_by":"unit","accommodation_type":"private"}}},
		{"id":"2","attributes":{"accommodation_offer":{"max_guests":2,"price":{"amount":50000,"currency_code":"EUR"}},"property":{"type":"apartment","rent_by":"unit","accommodation_type":"private"}}},
		{"id":"3","attributes":{"accommodation_offer":{"price":{"amount":90000,"currency_code":"EUR"}},"property":{"type":"apartment","rent_by":"property","accommodation_type":"private"}}}
	]}}}}</script>`
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/accommodation/lisbon" && r.URL.Path != "/accommodation/lisbon/f/entire-house" {
			t.Errorf("unexpected follow-up %s", r.URL)
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, page)
	}))
	t.Cleanup(srv.Close)
	enabled, base := uniplacesEnabled, uniplacesBaseURL
	uniplacesEnabled, uniplacesBaseURL = true, srv.URL
	t.Cleanup(func() { uniplacesEnabled, uniplacesBaseURL = enabled, base })
	opts := HotelSearchOptions{Guests: 2, pageCoverage: &hotelPageCoverage{}}
	rows, err := SearchUniplaces(context.Background(), "Lisbon", opts)
	if err != nil || calls.Load() != 1 || len(rows) != 2 || opts.pageCoverage.reason != "page_limit" ||
		rows[0].HotelID != "2" || rows[0].PropertyType != "private_room" || rows[1].PropertyType != "apartment" || !slices.Contains(rows[1].PriceWarnings, "occupancy_unverified") {
		t.Fatalf("unexpected result %v %v", rows, err)
	}
	opts.RoomType = "entire_home"
	rows, err = SearchUniplaces(context.Background(), "Lisbon", opts)
	if err != nil || calls.Load() != 2 || len(rows) != 1 || rows[0].HotelID != "3" {
		t.Fatalf("entire home: %v %v", rows, err)
	}
}
