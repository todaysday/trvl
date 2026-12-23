package mcp

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

func TestMCPSourceSchemasInCompactAndLegacySurfaces(t *testing.T) {
	t.Setenv(smartToolModeEnv, "")
	s := NewServer()
	if len(s.tools) != 1 || s.tools[0].InputSchema.Properties["sources"].Type != "array" {
		t.Fatal("compact router omitted sources")
	}
	for _, name := range []string{"search_flights", "search_hotels", "search_hotels_with_details", "search_ground", "plan_trip"} {
		if s.toolDefs[name].InputSchema.Properties["sources"].Type != "array" {
			t.Fatalf("%s has no source selection", name)
		}
	}
	for _, name := range []string{"hotel_prices", "hotel_reviews", "hotel_rooms"} {
		def := s.toolDefs[name]
		if def.InputSchema.Properties["source_ref"].Type != "object" || slices.Contains(def.InputSchema.Required, "hotel_id") {
			t.Fatalf("%s requires native ID for remote detail", name)
		}
	}
	if _, ok := s.toolDefs["watch_price"].InputSchema.Properties["sources"]; ok {
		t.Fatal("unsaved watch scope advertised")
	}
}

func TestMCPSmartSourceScopeIsInheritedWithoutWidening(t *testing.T) {
	s := NewServer()
	called := false
	s.handlers["search_hotels"] = func(ctx context.Context, args map[string]any, _ ElicitFunc, _ SamplingFunc, _ ProgressFunc) ([]ContentBlock, interface{}, error) {
		called = true
		if _, exists := args["sources"]; exists {
			t.Error("router global selection leaked as category-specific args")
		}
		_, selected, err := sources.Bind(ctx, nil, sources.Hotels)
		if err != nil || !reflect.DeepEqual(selected, []string{"google_hotels"}) || sources.Selected(ctx, "trivago") {
			t.Errorf("lost inherited scope %v %v", selected, err)
		}
		return nil, map[string]any{"success": true}, nil
	}
	args := map[string]any{"intent": "search_hotels", "sources": []any{"google_hotels", "go2trip"}, "params": map[string]any{"location": "Berlin", "check_in": "2027-04-01", "check_out": "2027-04-03"}}
	_, _, err := s.handlers["travel"](context.Background(), args, nil, nil, nil)
	if err != nil || !called {
		t.Fatalf("router: %v", err)
	}
	called = false
	args["sources"] = []any{"typo"}
	if _, _, err = s.handlers["travel"](context.Background(), args, nil, nil, nil); err == nil || called {
		t.Fatal("unknown source reached routed handler")
	}
}

func TestMCPSourceDetailsRouteOriginalIDAndNamespace(t *testing.T) {
	previous := sourceHotelDetailsFunc
	t.Cleanup(func() { sourceHotelDetailsFunc = previous })
	calls := 0
	sourceHotelDetailsFunc = func(ctx context.Context, source, kind string, args map[string]any) (any, error) {
		calls++
		if source != "pricewin" || kind != "rooms" || args["id"] != "opaque:123" || args["namespace"] != "booking" || args["url"] != "https://booking.com/hotel/ph/fixture.html" {
			t.Errorf("wrong detail request: %s %s %#v", source, kind, args)
		}
		if sources.Selected(ctx, "google_hotels") {
			t.Error("explicit source details allowed Google fallback")
		}
		return map[string]any{"refundable": false, "provider_payload": "untouched"}, nil
	}
	args := map[string]any{"source_ref": map[string]any{"source": "pricewin", "id": "opaque:123", "namespace": "booking", "url": "https://booking.com/hotel/ph/fixture.html"}, "check_in": "2027-04-01", "check_out": "2027-04-03"}
	_, data, err := handleHotelRooms(context.Background(), args, nil, nil, nil)
	if err != nil || calls != 1 {
		t.Fatalf("source details: %v calls=%d", err, calls)
	}
	response := data.(map[string]any)
	if response["source_ref"].(models.SourceRef).ID != "opaque:123" || response["details"].(map[string]any)["refundable"] != false {
		t.Fatal("source result was reinterpreted")
	}
	args["sources"] = []any{"google_hotels"}
	if _, _, err := handleHotelRooms(context.Background(), args, nil, nil, nil); err == nil || calls != 1 {
		t.Fatal("outside-scope detail source was called")
	}
}

func TestMCPHotelDetailsNeverUseRemoteIDAsNative(t *testing.T) {
	previousSearch, previousRooms, previousAmenities := searchHotelsFunc, getRoomAvailabilityWithOptsFunc, fetchHotelAmenitiesFunc
	t.Cleanup(func() {
		searchHotelsFunc = previousSearch
		getRoomAvailabilityWithOptsFunc = previousRooms
		fetchHotelAmenitiesFunc = previousAmenities
	})
	searchHotelsFunc = func(ctx context.Context, _ string, _ hotels.HotelSearchOptions) (*models.HotelSearchResult, error) {
		if sources.Selected(ctx, "google_hotels") {
			t.Error("scope missing on discovery")
		}
		return &models.HotelSearchResult{Success: true, Count: 1, Hotels: []models.HotelResult{{Name: "Fixture", HotelID: "/g/not-google", SourceRefs: []models.SourceRef{{Source: "openbnb", ID: "/g/not-google"}}, Price: 100, Currency: "USD", Sources: []models.PriceSource{{Provider: "openbnb", Price: 100, Currency: "USD", PriceBasis: models.PriceBasisLeadIn, PriceConfidence: models.PriceConfidenceUnverified}}}}}, nil
	}
	getRoomAvailabilityWithOptsFunc = func(context.Context, hotels.RoomSearchOptions) (*hotels.RoomAvailability, error) {
		t.Error("remote ID sent to native rooms")
		return nil, nil
	}
	fetchHotelAmenitiesFunc = func(context.Context, string) ([]string, error) {
		t.Error("remote ID sent to native amenities")
		return nil, nil
	}
	_, structured, err := handleSearchHotelsWithDetails(context.Background(), map[string]any{"location": "Berlin", "check_in": "2027-04-01", "check_out": "2027-04-03", "sources": []any{"openbnb"}}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	response := structured.(hotelDetailsSearchResponse)
	if len(response.Hotels) != 1 || len(response.Hotels[0].SourceRefs) != 1 || response.Hotels[0].SourceRefs[0].ID != "/g/not-google" {
		t.Fatal("provenance lost from composed details")
	}
}

func TestMCPGroundCompactionKeepsIndependentQuoteAndStationIDs(t *testing.T) {
	ref := models.SourceRef{Source: "virail", ID: "fare"}
	stop := models.GroundStop{ID: "station-id", IDNamespace: "registry", City: "A", Station: "A Main", Time: "2027-04-01T10:00"}
	route := models.GroundRoute{Provider: "virail", Type: "train", Price: 80, Currency: "EUR", SourceRefs: []models.SourceRef{ref}, Sources: []models.PriceSource{{Provider: "virail", Price: 100, Currency: "USD", SourceRefs: []models.SourceRef{ref}}}, Departure: stop, Arrival: models.GroundStop{City: "B"}, Legs: []models.GroundLeg{{Type: "train", Provider: "Rail", Departure: stop, Arrival: models.GroundStop{City: "B"}}}}
	raw, err := json.Marshal((groundDisplayOptions{}).route(route))
	if err != nil {
		t.Fatal(err)
	}
	var output map[string]any
	if err := json.Unmarshal(raw, &output); err != nil {
		t.Fatal(err)
	}
	if len(output["sources"].([]any)) != 1 || output["legs"].([]any)[0].(map[string]any)["departure"].(map[string]any)["id"] != "station-id" {
		t.Fatalf("compacted away provenance: %s", raw)
	}
}

func TestMCPSourceValidationRejectsMalformedArrays(t *testing.T) {
	for _, value := range []any{"openbnb", []any{"openbnb", 3}, nil, []any{"all", "virail"}} {
		if _, err := withRequestSources(context.Background(), map[string]any{"sources": value}); err == nil {
			t.Fatalf("accepted sources %#v", value)
		}
	}
}
