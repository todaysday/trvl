package mcp

import (
	"context"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
	"github.com/MikkoParkkola/trvl/internal/travelmcp"
)

func TestGetDetailsPriceWinHotelRedirects(t *testing.T) {
	t.Setenv(smartToolModeEnv, "core")
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	s := NewServer()
	in, out := futureDateAfter(60), futureDateAfter(63)
	ref := models.SourceRef{Source: "pricewin", Namespace: "booking", URL: "https://www.price.win/go/link1"}
	alt := models.SourceRef{Source: "pricewin", Namespace: "agoda", URL: "https://price.win/go/link2"}
	refs := []models.SourceRef{ref, alt, {Source: "pricewin", URL: ref.URL}}
	h := models.HotelResult{Name: "Grand", Address: "1 Road", Currency: "USD", Price: 240, BookingURL: ref.URL, SourceRefs: refs,
		Sources: models.HotelSources{{Provider: "pricewin", Seller: "booking", Price: 240, Currency: "USD", BookingURL: ref.URL, RateID: "abc"}}}
	stubHotelSearch(t, []models.HotelResult{h})
	oldSearch, oldDetail := recheckPriceWinHotel, sourceHotelDetailsFunc
	t.Cleanup(func() { recheckPriceWinHotel, sourceHotelDetailsFunc = oldSearch, oldDetail })
	var calls atomic.Int32
	recheckPriceWinHotel = func(ctx context.Context, hotel models.HotelResult, p travelmcp.HotelRequest) (map[string]any, error) {
		wantRefs := refs[:2]
		if calls.Add(1) == 2 {
			wantRefs = []models.SourceRef{alt}
		}
		if sources.ContextKey(ctx) != "pricewin" || !reflect.DeepEqual(hotel.SourceRefs, wantRefs) || hotel.Name != h.Name || hotel.Address != h.Address ||
			len(hotel.Sources) != 1 || hotel.Sources[0].BookingURL != ref.URL || hotel.Sources[0].RateID != "abc" ||
			p.Location != "Cebu" || p.CheckIn != in || p.CheckOut != out || p.Rooms != 2 || p.Adults != 3 || !reflect.DeepEqual(p.ChildrenAges, []int{6}) {
			t.Errorf("lost original selection: %+v %+v", hotel, p)
		}
		return map[string]any{"recheck_status": "provider_cached", "provider_cached": true, "price_verified": false}, nil
	}
	sourceHotelDetailsFunc = func(context.Context, string, string, map[string]any) (any, error) {
		t.Error("duplicate detail query")
		return nil, nil
	}
	msg, search, failed := callTool(t, s, "search_hotels", map[string]any{"compact": false,
		"min_price": 0, "max_price": 10000, "location": "Cebu", "check_in": in, "check_out": out, "guests": 4, "rooms": 2, "children_ages": []int{6}, "sources": []string{"pricewin"},
	})
	rows, _ := search["hotels"].([]any)
	if failed || len(rows) != 1 {
		t.Fatalf("hotel search failed: %s", msg)
	}
	id := rows[0].(map[string]any)["detail_id"]
	reply := getDetailsRequest(t, s, map[string]any{"detail_id": id, "sources": []string{"pricewin"}}, "partial")
	if calls.Load() != 1 || reply["results"].([]any)[0].(map[string]any)["status"] != "partial" {
		t.Fatalf("lost partial status or repeated search: %v", reply)
	}
	if _, _, failed := callTool(t, s, "get_details", map[string]any{"detail_id": id, "sources": []string{"booking"}}); !failed || calls.Load() != 1 {
		t.Fatal("rechecked a seller outside selected providers")
	}
	if msg, _, failed := callTool(t, s, "get_details", map[string]any{"detail_id": id, "pricewin_seller": "Unlisted"}); !failed || !strings.Contains(msg, "pricewin_seller") || calls.Load() != 1 {
		t.Fatalf("unknown seller reached provider: %s", msg)
	}
	got := getDetailsRequest(t, s, map[string]any{"detail_id": id, "pricewin_seller": "AgOdA"}, "partial")
	if calls.Load() != 2 || len(got["source_refs"].([]any)) != 1 {
		t.Fatalf("wrong seller: %v", got)
	}
}

func TestGetDetailsPriceWinBookingLink(t *testing.T) {
	t.Setenv(smartToolModeEnv, "core")
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	s := NewServer()
	old := sourceHotelDetailsFunc
	t.Cleanup(func() { sourceHotelDetailsFunc = old })
	var calls atomic.Int32
	ref := models.SourceRef{Source: "pricewin", Namespace: "booking", URL: "https://www.price.win/go/link-1"}
	sourceHotelDetailsFunc = func(_ context.Context, source, kind string, p map[string]any) (any, error) {
		if source != "pricewin" || kind != "rooms" || p["url"] != ref.URL {
			t.Error("unexpected lookup")
		}
		resolved := directBookingURL
		detailURL := directBookingURL
		switch calls.Add(1) {
		case 2:
			resolved = "https://www.booking.com.example.org/hotel/ph/other"
		case 3:
			detailURL = "https://www.booking.com/hotel/ph/different-property.html"
		}
		return map[string]any{"found": true, "ota": "booking", "propertyUrl": resolved, "matchedName": "Grand", "detail": map[string]any{"sourceUrl": detailURL}}, nil
	}
	args := map[string]any{"source_ref": ref, "check_in": futureDateAfter(30), "check_out": futureDateAfter(35)}
	ok := getDetailsRequest(t, s, args, "ok")
	details := ok["results"].([]any)[0].(map[string]any)["details"].(map[string]any)
	if details["price_verified"] != false || details["room_occupancy_verified"] != false {
		t.Fatalf("unverified units: %v", details)
	}
	getDetailsRequest(t, s, args, "error")
	getDetailsRequest(t, s, args, "error")
	for _, bad := range []string{"https://price.win/go/link?id=42", "https://www.price.win.example.org/go/link", "http://price.win/go/link", "https://user@price.win/go/test"} {
		other := ref
		other.URL = bad
		args["source_ref"] = other
		getDetailsRequest(t, s, args, "unsupported")
	}
	if calls.Load() != 3 {
		t.Fatal("followed invalid seller URL")
	}
}

func TestGetDetailsPriceWinFlightRequiresExplicitRefresh(t *testing.T) {
	t.Setenv(smartToolModeEnv, "core")
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	s := NewServer()
	old := recheckPriceWinFlight
	t.Cleanup(func() { recheckPriceWinFlight = old })
	day := futureDateAfter(60)
	ref := models.SourceRef{Source: "pricewin", URL: "https://www.price.win/go/flight1"}
	party := 2
	f := models.FlightResult{Provider: "pricewin", Price: 90, Currency: "USD", BookingURL: ref.URL, SourceRefs: []models.SourceRef{ref},
		Legs:    []models.FlightLeg{{DepartureAirport: models.AirportInfo{Code: "MNL"}, ArrivalAirport: models.AirportInfo{Code: "CEB"}, DepartureTime: day + "T10:00", ArrivalTime: day + "T11:00", AirlineCode: "PR", FlightNumber: "123"}},
		Sources: []models.PriceSource{{Provider: "pricewin", Seller: "Agoda", Price: 180, PriceBasis: "group_total", Currency: "USD", Cabin: "economy", Passengers: &party, BookingURL: ref.URL}}}
	alt := models.SourceRef{Source: "pricewin", URL: "https://www.price.win/go/flight2"}
	other := f.Sources[0]
	other.Seller, other.BookingURL = "Trip.com", alt.URL
	f.Sources = append(f.Sources, other)
	f.SourceRefs = append(f.SourceRefs, alt)
	stubFlightSearch(t, []models.FlightResult{f})
	var calls atomic.Int32
	recheckPriceWinFlight = func(ctx context.Context, got models.FlightResult) (map[string]any, error) {
		wantRefs := f.SourceRefs
		if calls.Add(1) == 2 {
			wantRefs = f.SourceRefs[:1]
		}
		if sources.ContextKey(ctx) != "pricewin" || !reflect.DeepEqual(got.SourceRefs, wantRefs) || !reflect.DeepEqual(got.Legs, f.Legs) || len(got.Sources) != len(wantRefs) ||
			got.Sources[0].Seller != "Agoda" || got.Sources[0].BookingURL != ref.URL || got.Sources[0].Passengers == nil || *got.Sources[0].Passengers != 2 {
			t.Errorf("lost party or itinerary: %+v", got)
		}
		return map[string]any{"recheck_status": "matched", "notice": "Party fare only", "fare_checked": true, "seller_quotes": got.Sources}, nil
	}
	msg, search, failed := callTool(t, s, "search_flights", map[string]any{"compact": false, "origin": "MNL", "destination": "CEB", "departure_date": day, "adults": 2, "sources": []string{"pricewin"}})
	rows, _ := search["flights"].([]any)
	if failed || len(rows) != 1 {
		t.Fatalf("flight search failed: %s", msg)
	}
	id := rows[0].(map[string]any)["detail_id"]
	getDetailsRequest(t, s, map[string]any{"detail_id": id}, "unsupported")
	getDetailsRequest(t, s, map[string]any{"source_ref": ref, "category": "flights", "force_refresh": true}, "unsupported")
	if calls.Load() != 0 {
		t.Fatal("repeated a route search without an explicit refresh and original snapshot")
	}
	got := getDetailsRequest(t, s, map[string]any{"detail_id": id, "force_refresh": true}, "ok")
	if calls.Load() != 1 || got["results"].([]any)[0].(map[string]any)["details"].(map[string]any)["fare_checked"] != true {
		t.Fatalf("missing refreshed fare: %v", got)
	}
	if _, _, failed := callTool(t, s, "get_details", map[string]any{"detail_id": id, "pricewin_seller": "Agoda"}); !failed || calls.Load() != 1 {
		t.Fatal("refreshed a fare without force_refresh=true")
	}
	batch := getDetailsRequest(t, s, map[string]any{"force_refresh": true, "items": []any{
		map[string]any{"detail_id": id, "pricewin_seller": "agoda"},
		map[string]any{"detail_id": id, "pricewin_seller": "Unknown"},
	}}, "partial")
	results := batch["items"].([]any)
	if calls.Load() != 2 || results[0].(map[string]any)["status"] != "ok" || results[1].(map[string]any)["status"] != "error" || !strings.Contains(argString(results[1].(map[string]any), "message"), "pricewin_seller") {
		t.Fatalf("seller filter lost in batch: %v", batch)
	}
}
