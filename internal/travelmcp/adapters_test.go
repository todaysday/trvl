package travelmcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/mcpbridge"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func fixtureSource(t *testing.T, source string, handlers map[string]func(map[string]any) any) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	s := mcp.NewServer(&mcp.Implementation{Name: source, Version: "fixture"}, nil)
	for name, handler := range handlers {
		s.AddTool(&mcp.Tool{Name: name, InputSchema: map[string]any{"type": "object"}}, func(ctx context.Context, r *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			var args map[string]any
			_ = json.Unmarshal(r.Params.Arguments, &args)
			return &mcp.CallToolResult{StructuredContent: handler(args), Content: []mcp.Content{}}, nil
		})
	}
	h := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true}))
	t.Cleanup(h.Close)
	config := filepath.Join(t.TempDir(), "sources.json")
	b, _ := json.Marshal(map[string]any{"mcpServers": map[string]mcpbridge.Config{source: {URL: h.URL}}})
	if err := os.WriteFile(config, b, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRVL_MCP_CONFIG", config)
}

func hotelRequest() HotelRequest {
	return HotelRequest{Location: "Manila", CheckIn: "2027-01-21", CheckOut: "2027-01-25", Adults: 2, Rooms: 1, Currency: "USD"}
}

func TestOpenBNBPreservesPartialStayAndUnknownTaxes(t *testing.T) {
	fixtureSource(t, "openbnb", map[string]func(map[string]any) any{"airbnb_search": func(args map[string]any) any {
		if args["checkin"] != "2027-01-21" || args["adults"] != float64(2) {
			t.Errorf("wrong request: %#v", args)
		}
		return map[string]any{"searchResults": []any{map[string]any{"id": "100", "name": "Condo 12A", "url": "https://www.airbnb.com/rooms/100", "rating": 4.8, "reviewCount": 12,
			"pricing": map[string]any{"stayTotal": 100, "currency": "USD", "checkin": "2027-01-22", "checkout": "2027-01-24", "taxesIncluded": nil, "feesIncluded": true}, "availability": map[string]any{"matchType": "partial_stay"}}}}
	}})
	hotels, status, meta := SearchHotelsWithMetadata(context.Background(), "openbnb", hotelRequest())
	if status.Status != models.StatusOK || status.Results != 0 || len(hotels) != 0 || meta == nil || len(meta.Alternatives) != 1 {
		t.Fatalf("%#v %#v", hotels, status)
	}
	hotels = meta.Alternatives
	q := hotels[0].Sources[0]
	if q.CheckIn == q.RequestedCheckIn || q.CheckOut == q.RequestedCheckOut || q.Availability != "partial_stay" || q.TaxesFeesIncluded != nil {
		t.Fatalf("lost actual dates or fabricated tax fact: %#v", q)
	}
	if hotels[0].SourceRefs[0].Namespace != "airbnb" || hotels[0].SourceDetails[0].RatingScale == nil {
		t.Fatal("lost provenance")
	}
}

func TestGHotelsErrorAndSyntheticRoom(t *testing.T) {
	req := hotelRequest()
	row := map[string]any{"name": "Example Hotel", "entity_key": "opaque-token", "google_hotel_id": "42", "price": map[string]any{"amount": 50, "currency": "USD", "check_in": req.CheckIn, "check_out": req.CheckOut},
		"rooms": []any{map[string]any{"name": "Standard Room", "rates": []any{map[string]any{"provider": "Agoda", "price": 50, "currency": "USD", "breakfast_included": false, "includes_taxes_and_fees": false, "cancellation": map[string]any{"kind": "unknown"}}}}}}
	h, ok := mapGHotel(row, req)
	if !ok || len(h.RoomTypes) != 1 {
		t.Fatal("missing rates")
	}
	if h.RoomTypes[0].Name != "" || h.RoomTypes[0].TaxesFeesIncluded != nil || h.RoomTypes[0].Refundable != nil || h.RoomTypes[0].PriceConfidence == "verified" {
		t.Fatalf("synthetic details promoted to facts: %#v", h.RoomTypes[0])
	}
	fixtureSource(t, "ghotels", map[string]func(map[string]any) any{"search_hotels": func(map[string]any) any {
		return map[string]any{"ok": false, "error": map[string]any{"message": "blocked"}}
	}})
	_, status := SearchHotels(context.Background(), "ghotels", req)
	if status.Status != models.StatusFailed {
		t.Fatalf("error envelope misclassified: %#v", status)
	}
}

func TestPriceWinPollingPaginationAndSellers(t *testing.T) {
	var polls int
	row := func(name string) map[string]any {
		return map[string]any{"name": name, "location": "One Street", "prices": map[string]any{
			"agoda": map[string]any{"price": 200, "currency": "USD", "url": "https://agoda.com/offer"}, "booking": map[string]any{"price": 220, "currency": "EUR", "url": "https://booking.com/hotel/a"}}}
	}
	fixtureSource(t, "pricewin", map[string]func(map[string]any) any{
		"search_hotels_live": func(args map[string]any) any {
			if _, ok := args["childAges"]; ok {
				t.Error("nil ages sent to nonnullable schema")
			}
			return map[string]any{"sessionId": "session", "status": "processing", "hotels": []any{}}
		},
		"poll_search_results": func(args map[string]any) any {
			polls++
			if args["sessionId"] != "session" || args["nights"] != float64(4) {
				t.Errorf("lost session/dates: %#v", args)
			}
			if args["offset"] == float64(0) {
				return map[string]any{"status": "completed", "hotels": []any{row("Hotel A")}, "hasMore": true}
			}
			return map[string]any{"status": "completed", "hotels": []any{row("Hotel B")}, "hasMore": false}
		},
	})
	h, status := SearchHotels(context.Background(), "pricewin", hotelRequest())
	if status.Status != models.StatusOK || len(h) != 2 || polls != 2 {
		t.Fatalf("pagination lost: len=%d polls=%d %#v", len(h), polls, status)
	}
	if len(h[0].Sources) != 2 || h[0].Sources[0].Price != 200 || h[0].Sources[0].PriceBasis != "room_total" || h[0].Sources[0].Seller != "agoda" {
		t.Fatalf("seller/total lost: %#v", h[0])
	}
}

func TestPriceWinFlightOffersKeepGroupPrices(t *testing.T) {
	row := map[string]any{"flightNumber": "PR123", "airline": "Philippine", "duration": 70, "stops": 0, "cabin": "economy", "departure": map[string]any{"airport": "MNL", "date": "2027-01-21", "time": "10:00"}, "arrival": map[string]any{"airport": "CEB", "date": "2027-01-21", "time": "11:10"},
		"offers": []any{map[string]any{"agent": "Agoda", "price": 180, "pricePerTraveler": 90, "currency": "USD", "bookingUrl": "https://agoda.com/flight"}, map[string]any{"agent": "Booking", "price": 200, "pricePerTraveler": 100, "currency": "USD", "bookingUrl": "https://booking.com/flight"}}}
	f, err := mapPriceWinFlights(map[string]any{"outboundFlights": []any{row}}, FlightRequest{Adults: 2, CabinClass: "economy"})
	if err != nil || len(f) != 1 {
		t.Fatalf("%#v %v", f, err)
	}
	if f[0].Price != 90 || len(f[0].Sources) != 2 || f[0].Sources[0].Price != 180 || *f[0].Sources[0].Passengers != 2 {
		t.Fatalf("party quote changed: %#v", f[0])
	}
}

func TestGo2TripNativeRoundTripAndCurrency(t *testing.T) {
	leg := func(from, to, date string) map[string]any {
		return map[string]any{"from": from, "to": to, "duration_minutes": 80, "flights": []any{map[string]any{"from": from, "to": to, "departure_local": date + "T10:00", "arrival_local": date + "T11:20", "flight_number": "AA123", "duration_minutes": 80, "cabin": "Y", "brand": "FLEX", "checked_bag_included": true, "terminal_from": "1"}}}
	}
	fixtureSource(t, "go2trip", map[string]func(map[string]any) any{"search_flights": func(args map[string]any) any {
		if _, ok := args["currency"]; ok {
			t.Error("invented unsupported currency argument")
		}
		if args["flight_class"] != "tour" || args["return_date"] != "2027-01-25" {
			t.Error("wrong round-trip request")
		}
		return map[string]any{"flights": []any{map[string]any{"outbound": leg("MNL", "CEB", "2027-01-21"), "inbound": leg("CEB", "MNL", "2027-01-25"), "price": 300, "currency": "GBP", "deep_link": "https://www.go2trip.com/booking/123"}}, "total": 1}
	}})
	f, s := SearchFlights(context.Background(), "go2trip", FlightRequest{Origin: "MNL", Destination: "CEB", Date: "2027-01-21", ReturnDate: "2027-01-25", Adults: 2, Currency: "USD"})
	if s.Status != models.StatusOK || len(f) != 1 || f[0].FareType != models.FareRoundTrip || f[0].Price != 150 || f[0].Currency != "GBP" {
		t.Fatalf("bad native quote %#v %#v", f, s)
	}
	if f[0].Legs[1].Direction != "inbound" || f[0].Legs[0].FareBrand != "FLEX" || f[0].CheckedBagsIncluded != nil {
		t.Fatal("lost segments or invented bag count")
	}
}

func TestVirailSingleQueryForSeveralModes(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	fixtureSource(t, "virail", map[string]func(map[string]any) any{"search_transport": func(map[string]any) any {
		mu.Lock()
		calls++
		mu.Unlock()
		return map[string]any{"status": "partial", "trips": []any{map[string]any{"id": "r1", "transport": []any{"train"}, "carrier": "Rail", "departureName": "Central", "arrivalName": "North", "departureTime": "2027-01-21T10:00+08:00", "arrivalTime": "2027-01-21T12:00+08:00", "price": 30, "currency": "USD", "transfers": 0}, map[string]any{"id": "f1", "transport": []any{"flight"}, "departureName": "Manila", "arrivalName": "Cebu", "price": 100, "currency": "USD"}}}
	}})
	ctx := WithRequestCache(context.Background())
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		r, s := SearchGround(ctx, "virail", GroundRequest{From: "MNL", To: "CEB", Date: "2027-01-21", Adults: 2, Currency: "USD"})
		if len(r) != 1 || s.Status != models.StatusPartial {
			t.Errorf("bad ground %d %#v", len(r), s)
		}
	}()
	go func() {
		defer wg.Done()
		r, s := SearchFlights(ctx, "virail", FlightRequest{Origin: "MNL", Destination: "CEB", Date: "2027-01-21", Adults: 2, Currency: "USD"})
		if len(r) != 1 || s.Status != models.StatusPartial {
			t.Errorf("bad flights %d %#v", len(r), s)
		}
	}()
	wg.Wait()
	if calls != 1 {
		t.Fatalf("duplicated logical query: %d", calls)
	}
}

func TestDetailsUseOriginalSourceIdentifiers(t *testing.T) {
	want := map[string]any{"propertyUrl": "https://booking.com/hotel/ph/example.html", "checkIn": "2027-01-21", "checkOut": "2027-01-25", "adults": float64(2)}
	fixtureSource(t, "pricewin", map[string]func(map[string]any) any{"get_ota_hotel_detail": func(args map[string]any) any {
		if !reflect.DeepEqual(args, want) {
			t.Errorf("incorrect schema %#v", args)
		}
		return map[string]any{"rooms": []any{}}
	}})
	_, err := Details(context.Background(), "pricewin", "rooms", map[string]any{"namespace": "booking", "id": "google-id-must-not-be-sent", "url": want["propertyUrl"], "check_in": want["checkIn"], "check_out": want["checkOut"], "adults": 2})
	if err != nil {
		t.Fatal(err)
	}
}

func TestNoConnectionWhenOccupancyUnsupported(t *testing.T) {
	t.Setenv("TRVL_MCP_CONFIG", "")
	r := hotelRequest()
	r.Rooms = 2
	_, s := SearchHotels(context.Background(), "ghotels", r)
	if s.Status != models.StatusSkipped || !strings.Contains(s.Error, "multiple rooms") {
		t.Fatalf("wrong occupancy accepted: %#v", s)
	}
	_, s = SearchHotels(context.Background(), "pricewin", hotelRequest())
	if s.Status != models.StatusNotConfigured {
		t.Fatalf("missing config looks empty: %#v", s)
	}
}

func TestOpenBNBPaginationFailurePreservesRows(t *testing.T) {
	fixtureSource(t, "openbnb", map[string]func(map[string]any) any{"airbnb_search": func(args map[string]any) any {
		if args["targetResults"] != float64(100) {
			t.Errorf("target exceeds actual schema: %#v", args)
		}
		return map[string]any{"searchResults": []any{map[string]any{"id": "100", "name": "Home", "photos": []any{map[string]any{"url": "https://example.com/photo.jpg"}}}},
			"autoPagination": map[string]any{"stopReason": "page_failed", "error": "private diagnostic must not escape"}}
	}})
	req := hotelRequest()
	req.Limit = 300
	h, s := SearchHotels(context.Background(), "openbnb", req)
	if len(h) != 1 || s.Status != models.StatusPartial || h[0].ImageURL == "" || strings.Contains(s.Error, "private diagnostic") {
		t.Fatalf("partial response mishandled: %#v %#v", h, s)
	}
}

func TestOpenBNBReviewsUseOffsetWithoutBookingArguments(t *testing.T) {
	want := map[string]any{"id": "100", "offset": float64(20), "limit": float64(10), "sortingPreference": "MOST_RECENT", "query": "quiet", "tagName": "CLEANLINESS"}
	fixtureSource(t, "openbnb", map[string]func(map[string]any) any{"airbnb_listing_reviews": func(args map[string]any) any {
		if !reflect.DeepEqual(args, want) {
			t.Errorf("wrong strict reviews arguments: %#v", args)
		}
		return map[string]any{"reviews": []any{}, "nextOffset": 30}
	}})
	params := map[string]any{"id": "100", "offset": 20, "limit": 10, "sortingPreference": "MOST_RECENT", "query": "quiet", "tagName": "CLEANLINESS", "check_in": "2027-01-21", "adults": 2, "rooms": 3}
	data, err := Details(context.Background(), "openbnb", "reviews", params)
	if err != nil || number(object(data)["nextOffset"]) != 30 {
		t.Fatalf("review pagination lost: %#v %v", data, err)
	}
}

func TestOpenBNBDetailRequiresMatchingQuoteAndPreservesFullPayload(t *testing.T) {
	for _, available := range []bool{true, false} {
		t.Run(map[bool]string{true: "available", false: "unavailable"}[available], func(t *testing.T) {
			req := hotelRequest()
			h, _ := mapOpenBNB(map[string]any{"id": "100", "name": "Home", "url": "https://www.airbnb.com/rooms/100", "pricing": map[string]any{"stayTotal": 150, "currency": "USD", "checkin": req.CheckIn, "checkout": req.CheckOut}, "availability": map[string]any{"matchType": "exact_dates"}}, req)
			fixtureSource(t, "openbnb", map[string]func(map[string]any) any{"airbnb_listing_details": func(args map[string]any) any {
				return map[string]any{"listingId": "100", "listingUrl": "https://www.airbnb.com/rooms/100", "listing": map[string]any{
					"title": "Home", "personCapacity": 3, "buildingType": "apartment", "houseRules": map[string]any{"quietHours": "22:00"},
					"booking": map[string]any{"source": "airbnb_dated_quote", "quoteStatus": "checked", "datesVerified": true, "requestedCheckin": req.CheckIn, "requestedCheckout": req.CheckOut,
						"guests": map[string]any{"adults": 2, "children": 0}, "available": available, "pricingStatus": "quoted",
						"pricing":            map[string]any{"stayTotal": 180, "currency": "USD", "checkin": req.CheckIn, "checkout": req.CheckOut, "taxesIncluded": nil, "feesIncluded": true},
						"cancellationPolicy": map[string]any{"summary": "See conditions"}}}}
			}})
			enriched, err := EnrichHotel(context.Background(), "openbnb", h, req)
			if err != nil {
				t.Fatal(err)
			}
			if available && (len(enriched.RoomTypes) != 1 || enriched.Price != 180 || enriched.RoomTypes[0].Refundable != nil || enriched.RoomTypes[0].TaxesFeesIncluded != nil) {
				t.Fatalf("quote/unknown conditions lost: %#v", enriched)
			}
			if !available && (enriched.Price != 0 || len(enriched.RoomTypes) != 0 || enriched.Sources[0].Price != 150 || enriched.Sources[0].Availability != "unavailable") {
				t.Fatalf("unavailable stay priced or original quote lost: %#v", enriched)
			}
			if !strings.Contains(string(enriched.SourceDetails[len(enriched.SourceDetails)-1].Details), "quietHours") {
				t.Fatal("unmodeled source facts were discarded")
			}
		})
	}
}

func TestPriceWinBookingEnrichmentPreservesOpaqueDetails(t *testing.T) {
	fixtureSource(t, "pricewin", map[string]func(map[string]any) any{"get_ota_hotel_detail": func(args map[string]any) any {
		if args["propertyUrl"] != "https://booking.com/hotel/ph/example.html" {
			t.Errorf("source identifier was changed: %#v", args)
		}
		return map[string]any{"rooms": []any{map[string]any{"opaqueRateID": "source-only", "unknownTerms": false}}}
	}})
	h := models.HotelResult{Name: "Hotel", SourceRefs: []models.SourceRef{{Source: "pricewin", Namespace: "booking", URL: "https://booking.com/hotel/ph/example.html"}}}
	enriched, err := EnrichHotel(context.Background(), "pricewin", h, hotelRequest())
	if err != nil || len(enriched.RoomTypes) != 0 || len(enriched.SourceDetails) == 0 || !strings.Contains(string(enriched.SourceDetails[0].Details), "source-only") {
		t.Fatalf("opaque detail lost or misrepresented: %#v %v", enriched, err)
	}
}

func TestVirailUnsupportedFlightVariantsNeverConnect(t *testing.T) {
	t.Setenv("TRVL_MCP_CONFIG", "")
	for _, req := range []FlightRequest{{ReturnDate: "2027-01-25"}, {CabinClass: "business"}} {
		_, status := SearchFlights(context.Background(), "virail", req)
		if status.Status != models.StatusSkipped {
			t.Fatalf("unsupported request became a one-way/default-cabin search: %#v", status)
		}
	}
}

func TestUnknownNumericFactsStayUnknown(t *testing.T) {
	for _, value := range []any{nil, "", "unknown", -1, 1.5} {
		if optionalInt(value) != nil {
			t.Fatalf("unknown numeric fact turned into a count: %#v", value)
		}
	}
	if n := optionalInt(json.Number("0")); n == nil || *n != 0 {
		t.Fatal("explicit zero was lost")
	}
}
