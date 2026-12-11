package mcp

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
	"github.com/MikkoParkkola/trvl/internal/travelmcp"
)

const directBookingURL = "https://www.booking.com/hotel/ph/seaview.html?aid=fixture"
const directCombinedURL = "https://www.hotelscombined.com/hotels/Grand,City-p1-h321-details/2027-03-01/2027-03-03/2adults"

func TestHotelDetailReferenceTypes(t *testing.T) {
	for _, ref := range []models.SourceRef{
		{Source: "google_hotels", ID: "/g/hotel", Namespace: "google_hotel_id"},
		{Source: "google_hotels", ID: "ChIJxyz"},
		{Source: "booking", URL: directBookingURL},
		{Source: "agoda", ID: "123"},
		{Source: "Booking.com", URL: directBookingURL, Kind: "property"},
		{Source: "ghotels", ID: "opaque", Namespace: "ghotels"},
		{Source: "openbnb", ID: "7", Namespace: "airbnb"},
		{Source: "openbnb", URL: "https://www.airbnb.com/rooms/7"},
		{Source: "pricewin", Namespace: "booking", URL: directBookingURL},
		{Source: "pricewin", Namespace: "opentravel", ID: "27"},
		{Source: "hotelscombined", Namespace: "hotelscombined_hotel", ID: "321", URL: directCombinedURL},
	} {
		if !hotelDetailSupported(ref) {
			t.Errorf("missing detail route %+v", ref)
		}
		for _, k := range []string{"room", "rate", "aggregate", "quote"} {
			ref.Kind = k
			if hotelDetailSupported(ref) {
				t.Errorf("accepted non-property %+v", ref)
			}
		}
	}

	for _, ref := range []models.SourceRef{
		{Source: "google_hotels", ID: "123"},
		{Source: "google_hotels", ID: "/g/hotel?query=other"},
		{Source: "google_hotels", ID: "/g/hotel", Namespace: "ghotels"},
		{Source: "ghotels", ID: "/g/hotel", Namespace: "google_hotel_id"},
		{Source: "ghotels", ID: "foreign", Namespace: "google_kgmid"},
		{Source: "ghotels", ID: "foreign", Namespace: "google_fid"},
		{Source: "booking", URL: "https://www.booking.com/searchresults.html?ss=Paris"},
		{Source: "booking", URL: "https://www.booking.com/hotel/"},
		{Source: "booking", URL: "https://www.example.com/hotel/fr/sample.html"},
		{Source: "pricewin", Namespace: "booking", ID: "offer-id"},
		{Source: "pricewin", Namespace: "agoda", URL: directBookingURL},
		{Source: "pricewin", Namespace: "pricewin_booking", URL: directBookingURL},
		{Source: "pricewin", Namespace: "opentravel_room", ID: "room-id"},
		{Source: "openbnb", ID: "8", URL: "https://www.airbnb.com/rooms/7"},
		{Source: "openbnb", URL: "https://www.airbnb.com/s/Paris"},
		{Source: "hotelscombined", Namespace: "hotelscombined_hotel", ID: "999", URL: directCombinedURL},
		{Source: "hotelscombined", Namespace: "search_name", ID: "Grand"},
		{Source: "agoda", ID: "123", Namespace: "booking"},
		{Source: "unknown", ID: "/g/hotel"},
	} {
		if hotelDetailSupported(ref) {
			t.Errorf("wrong detail route %+v", ref)
		}
		if _, err := fetchHotelDetails(context.Background(), ref, nil); !errors.Is(err, travelmcp.ErrUnsupported) {
			t.Errorf("unexpected error for %+v: %v", ref, err)
		}
	}
}

func TestFetchHotelDetailsSingleBridgeCall(t *testing.T) {
	old := sourceHotelDetailsFunc
	t.Cleanup(func() { sourceHotelDetailsFunc = old })
	args := map[string]any{"check_in": futureDateAfter(30), "check_out": futureDateAfter(33), "adults": 2, "rooms": 1, "children_ages": []any{float64(5)}, "currency": "EUR", "name": "Grand"}
	for _, ref := range []models.SourceRef{
		{Source: "openbnb", Namespace: "airbnb", ID: "123", URL: "https://www.airbnb.com/rooms/123"},
		{Source: "pricewin", Namespace: "booking", URL: directBookingURL},
		{Source: "pricewin", Namespace: "opentravel", ID: "123"},
		{Source: "ghotels", Namespace: "ghotels", ID: "123"},
		{Source: "hotelscombined", Namespace: "hotelscombined_hotel", ID: "321", URL: directCombinedURL},
	} {
		calls := 0
		raw := map[string]any{"photos": []string{"fixture"}, "rooms": []any{map[string]any{"refundable": false, "taxes": nil}}}
		sourceHotelDetailsFunc = func(ctx context.Context, source, kind string, p map[string]any) (any, error) {
			calls++
			if source != ref.Source || kind != "rooms" || p["id"] != ref.ID || p["url"] != ref.URL || p["namespace"] != ref.Namespace || p["name"] != "Grand" || p["currency"] != "USD" || p["check_in"] != args["check_in"] || p["check_out"] != args["check_out"] || !reflect.DeepEqual(p["children_ages"], []int{5}) || sources.ContextKey(ctx) != source {
				t.Errorf("changed original detail request %s %s %+v", source, kind, p)
			}
			return raw, nil
		}
		got, err := fetchHotelDetails(context.Background(), ref, args)
		if err != nil || calls != 1 || !reflect.DeepEqual(got, raw) {
			t.Fatalf("calls=%d got=%+v err=%v", calls, got, err)
		}
		ctx, _ := sources.With(context.Background(), []string{"agoda"})
		if _, err := fetchHotelDetails(ctx, ref, args); err == nil || calls != 1 {
			t.Fatalf("widened scope for %+v", ref)
		}
	}
}

func TestFetchHotelDetailsConflictingID(t *testing.T) {
	for _, tc := range []struct {
		ref    models.SourceRef
		result map[string]any
	}{
		{models.SourceRef{Source: "openbnb", ID: "1"}, map[string]any{"listingId": "2"}},
		{models.SourceRef{Source: "openbnb", URL: "https://www.airbnb.com/rooms/1"}, map[string]any{"listingId": "2"}},
		{models.SourceRef{Source: "pricewin", Namespace: "opentravel", ID: "1"}, map[string]any{"property": map[string]any{"propertyId": "2"}}},
		{models.SourceRef{Source: "ghotels", Namespace: "ghotels", ID: "1"}, map[string]any{"results": []any{map[string]any{"entity_key": "2"}}}},
	} {
		if err := checkHotelDetailIdentity(tc.ref, tc.result); err == nil {
			t.Errorf("accepted conflicting %+v", tc.ref)
		}
	}
}

func TestFetchHotelDetailsBookingOnly(t *testing.T) {
	original := hotels.FetchBookingRoomsForStay
	t.Cleanup(func() { hotels.FetchBookingRoomsForStay = original })
	calls := 0
	args := map[string]any{"check_in": futureDateAfter(14), "check_out": futureDateAfter(18), "adults": 3, "rooms": 2, "children_ages": []int{5, 12}}
	rows := []hotels.RoomType{{Name: "Suite", Description: "Sea view", TotalPrice: 420, Currency: "USD", CancellationPolicy: "Free until check-in"}}
	hotels.FetchBookingRoomsForStay = func(ctx context.Context, req hotels.BookingRoomRequest) ([]hotels.RoomType, error) {
		calls++
		if sources.ContextKey(ctx) != "booking" || req.URL != directBookingURL || req.CheckIn != args["check_in"] || req.CheckOut != args["check_out"] || req.Adults != 3 || req.Rooms != 2 || !reflect.DeepEqual(req.ChildrenAges, []int{5, 12}) {
			t.Errorf("wrong booking request %+v", req)
		}
		return rows, nil
	}
	result, err := fetchHotelDetails(context.Background(), models.SourceRef{Source: "booking.com", URL: directBookingURL}, args)
	if err != nil || calls != 1 || !reflect.DeepEqual(result["rooms"], rows) || result["room_occupancy_verified"] != false || result["room_occupancy_requested"] != true {
		t.Fatalf("unexpected room details %+v, calls=%d err=%v", result, calls, err)
	}
}
