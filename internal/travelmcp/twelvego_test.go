package travelmcp

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTwelveGoSearch(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/nuxt/en/typeahead/fetch":
			switch r.URL.Query().Get("query") {
			case "Bangkok":
				fmt.Fprint(w, `[{"id":"1p","name":"Bangkok","name_en":"Bangkok","slug":"bangkok"}]`)
			case "Pattaya":
				fmt.Fprint(w, `[{"id":"88p","name":"Pattaya","name_en":"Pattaya","slug":"pattaya"}]`)
			default:
				fmt.Fprint(w, `[]`)
			}
		case "/api/nuxt/en/tripsV2/search":
			if r.URL.Query().Get("fromId") != "1p" || r.URL.Query().Get("toId") != "88p" || r.URL.Query().Get("date") != "2027-02-10" || r.URL.Query().Get("people") != "2" {
				t.Error("search parameters lost")
			}
			fmt.Fprint(w, `{"trips":[{"id":"trip1","duration":140,"from":{"id":1,"name_full":"Bangkok station"},"to":{"id":2,"name_full":"Pattaya station"},"operators":[{"name":"Bus operator"}],"vehclasses":["bus"],"travel_options":[{"trip_key":"a","price":{"value":169,"fxcode":"THB"},"is_bookable":true,"dep_time":"2027-02-10 06:00:00","arr_time":"2027-02-10 08:20:00","available_seats":20,"class":{"name":"Express"}},{"price":{"value":10,"fxcode":"THB"},"is_bookable":false,"dep_time":"2027-02-10 07:00:00","arr_time":"2027-02-10 09:00:00"},{"price":{"value":10,"fxcode":"THB"},"is_bookable":true,"dep_time":"2027-02-11 07:00:00","arr_time":"2027-02-11 09:00:00"}]}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer s.Close()
	c := twelveGoClient{base: s.URL, http: s.Client()}
	rows, err := c.search(context.Background(), GroundRequest{From: "Bangkok", To: "Pattaya", Date: "2027-02-10", Adults: 2})
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows=%#v err=%v", rows, err)
	}
	r := rows[0]
	if r.Price != 169 || r.Currency != "THB" || r.Departure.Time != "2027-02-10T06:00:00" || !strings.Contains(r.BookingURL, "bangkok/pattaya") || len(r.Sources) != 1 || r.Sources[0].PriceBasis != "unverified" {
		t.Fatalf("unexpected route %#v", r)
	}
}
func TestTwelveGoRejectsAmbiguousLocationAndMalformedResponse(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"id":"1p","name":"Springfield","slug":"springfield"},{"id":"2p","name":"Springfield","slug":"springfield-2"}]`)
	}))
	defer s.Close()
	c := twelveGoClient{base: s.URL, http: s.Client()}
	if _, err := c.place(context.Background(), "Springfield"); err == nil {
		t.Fatal("ambiguous location accepted")
	}
	if _, err := c.search(context.Background(), GroundRequest{Date: "invalid"}); err == nil {
		t.Fatal("invalid date accepted")
	}
}
