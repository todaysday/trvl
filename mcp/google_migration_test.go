package mcp

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

func TestGoogleMigrationOneSearchAndDefaultOrder(t *testing.T) {
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	stubHotelSearch(t, []models.HotelResult{metadataHotel()})
	stub := searchHotelsFunc
	calls := 0
	searchHotelsFunc = func(ctx context.Context, location string, opts hotels.HotelSearchOptions) (*models.HotelSearchResult, error) {
		calls++
		if !slices.Equal(opts.Sources, []string{"google_hotels"}) || opts.Sort != "total_price" || !opts.DefaultSort || !hotels.GoogleRPCSearch(opts) {
			t.Errorf("selection %v, default sort %q, brands %v", opts.Sources, opts.Sort, opts.Brands)
		}
		result, err := stub(ctx, location, opts)
		result.ProviderStatuses = []models.ProviderStatus{{ID: "google_hotels", Status: models.StatusPartial, Results: 1}}
		return result, err
	}
	for _, via := range []string{"search_hotels", "travel"} {
		args := mergeArgs(budgetHotelArgs, map[string]any{"sources": []string{"google_hotels", "google_hotels"}, "brands": []string{"hilton"}, "enrich_rooms": false})
		if via == "travel" {
			args = map[string]any{"intent": "search_hotels", "params": args}
		}
		got := callGroundTool(t, via, args)
		if got.isError {
			t.Fatal(got.errText)
		}
		raw, _ := json.Marshal(replyBody(t, got)["ordering_by_source"])
		var orders map[string]hotelSearchOrdering
		if err := json.Unmarshal(raw, &orders); err != nil {
			t.Fatal(err)
		}
		order := orders["google_hotels"]
		if len(orders) != 1 || !order.Defaulted || order.Sort != "total_price" || order.SortOrder != "asc" || order.Scope != sources.OrderingFetchedResults || order.SourceOrder != "rpc:3" || order.ProviderStatus != models.StatusPartial {
			t.Errorf("%s order: %s", via, raw)
		}
	}
	if calls != 2 {
		t.Fatalf("got %d searches for two requests", calls)
	}
}

func TestGoogleMigrationNativeReferencesAndIDs(t *testing.T) {
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	old := googleEntityDetails
	t.Cleanup(func() { googleEntityDetails = old })
	inferred := models.SourceRef{Source: "google_hotels", ID: "ChYInb3Dn7D48odRGgovbS8wODBteGw4EAE"}
	entity := models.SourceRef{Source: "google_hotels", Namespace: googleEntityNS, ID: inferred.ID}
	fid := models.SourceRef{Source: "google_hotels", Namespace: "google_hotel_id", ID: "0x12:0xabc"}
	var calls atomic.Int32
	googleEntityDetails = func(ctx context.Context, key string, o hotels.HotelPriceOpts) (map[string]any, error) {
		calls.Add(1)
		if key != inferred.ID || sources.ContextKey(ctx) != "google_hotels" {
			t.Errorf("wrong key or scope %s %s", key, sources.ContextKey(ctx))
		}
		return map[string]any{"name": "Bay Hotel", "reviews_status": "sample"}, nil
	}
	s := NewServer()
	args := map[string]any{"check_in": futureDateAfter(10), "check_out": futureDateAfter(11), "sources": []string{"google_hotels"}}
	for _, refs := range [][]models.SourceRef{{inferred}, {fid, entity, inferred}, {inferred, fid}} {
		calls.Store(0)
		args["source_refs"] = refs
		body := getDetailsRequest(t, s, args, "ok")
		results, _ := body["results"].([]any)
		if calls.Load() != 1 || len(results) != 1 {
			t.Fatalf("got %d details and %d lookups", len(results), calls.Load())
		}
	}
	calls.Store(0)
	args["source_refs"] = []models.SourceRef{inferred, fid, {Source: "google_hotels", Namespace: googleEntityNS, ID: "ChYImeqn5sP5xYFQGgovbS8wOXJ0bXZ2EAE"}}
	getDetailsRequest(t, s, args, "ambiguous")
	if calls.Load() != 0 {
		t.Fatal("resolved conflicting Google identities")
	}
}

func TestGoogleMigrationEntityOnlyShortlist(t *testing.T) {
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	const key = "ChYInb3Dn7D48odRGgovbS8wODBteGw4EAE"
	h := models.HotelResult{HotelID: key, Name: "Hotel with partner rates", Currency: "USD", Price: 90, HeadlineProvider: "google_hotels",
		SourceRefs: []models.SourceRef{{Source: "google_hotels", Namespace: googleEntityNS, ID: key}}}
	stubHotelSearch(t, []models.HotelResult{h})
	saved := getRoomAvailabilityWithOptsFunc
	t.Cleanup(func() { getRoomAvailabilityWithOptsFunc = saved })
	var calls atomic.Int32
	getRoomAvailabilityWithOptsFunc = func(ctx context.Context, o hotels.RoomSearchOptions) (*hotels.RoomAvailability, error) {
		calls.Add(1)
		if o.HotelID != "" || o.GoogleEntityKey != key || sources.ContextKey(ctx) != "google_hotels" {
			t.Errorf("wrong entity dispatch: %+v", o)
		}
		return &hotels.RoomAvailability{Success: true, HotelID: key, Rooms: []hotels.RoomType{{Name: "Twin", Source: "google_hotels", Provider: "Example", Price: 83, NightlyPrice: 83, PriceConfidence: models.PriceConfidenceUnverified, PriceBasis: models.PriceBasisRoomNightly, MatchConfidence: models.RoomInventoryMatchPropertyLevelOnly, Currency: "USD"}}}, nil
	}
	for _, name := range []string{"search_hotels_with_details", "search_accommodations"} {
		args := mergeArgs(budgetHotelArgs, map[string]any{"sources": []string{"google_hotels"}, "enrich_rooms": false, "special_offers": true})
		got := callGroundTool(t, name, args)
		if got.isError {
			t.Fatal(got.errText)
		}
		if calls.Swap(0) != 1 {
			t.Errorf("%s ignored or repeated the Google key lookup", name)
		}
		assertUnderPromise(t, got)
	}
}

func TestRetiredGoogleAdapterBlockedBeforeLookup(t *testing.T) {
	t.Setenv(smartToolModeEnv, "core")
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	s := NewServer()
	originalSearch, originalEntity, originalCompare := searchHotelsFunc, googleEntityDetails, compareNamedStay
	t.Cleanup(func() {
		searchHotelsFunc, googleEntityDetails, compareNamedStay = originalSearch, originalEntity, originalCompare
	})
	var calls atomic.Int32
	searchHotelsFunc = func(context.Context, string, hotels.HotelSearchOptions) (*models.HotelSearchResult, error) {
		calls.Add(1)
		return &models.HotelSearchResult{}, nil
	}
	googleEntityDetails = func(context.Context, string, hotels.HotelPriceOpts) (map[string]any, error) {
		calls.Add(1)
		return nil, nil
	}
	compareNamedStay = func(context.Context, string, string, hotels.HotelSearchOptions) ([]models.HotelResult, []models.ProviderStatus, error) {
		calls.Add(1)
		return nil, nil, nil
	}
	const key = "ChYInb3Dn7D48odRGgovbS8wODBteGw4EAE"
	legacy := models.SourceRef{Source: "ghotels", Namespace: "ghotels", ID: key}
	live := models.SourceRef{Source: "google_hotels", Namespace: googleEntityNS, ID: key}
	params := map[string]any{"check_in": futureDateAfter(24), "check_out": futureDateAfter(27)}
	id := s.saveDetail(map[string]any{"source_refs": []models.SourceRef{legacy}, "detail_params": params, "search_snapshot": map[string]any{"name": "Beach Hotel", "location": "Manila"}})
	if id == "" {
		t.Fatal("missing test card")
	}
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"search_hotels", mergeArgs(budgetHotelArgs, map[string]any{"sources": []string{"ghotels", "google_hotels"}})},
		{"search_accommodations", mergeArgs(budgetHotelArgs, map[string]any{"sources": []string{"ghotels"}})},
		{"search_accommodations", mergeArgs(budgetHotelArgs, map[string]any{"source": "ghotels", "source_id": key})},
		{"search_accommodations", mergeArgs(budgetHotelArgs, map[string]any{"source_ref": legacy})},
		{"travel", map[string]any{"intent": "search_hotels", "sources": []string{"trvl.ghotels"}, "params": budgetHotelArgs}},
		{"providers_list", map[string]any{"provider": "ghotels", "category": "hotels"}},
		{"list_filters", map[string]any{"provider": "ghotels"}},
		{"list_amenities", map[string]any{"sources": []string{"ghotels"}}},
		{"hotel_prices", mergeArgs(params, map[string]any{"source_ref": legacy})},
		{"hotel_rooms", mergeArgs(params, map[string]any{"source": "ghotels", "source_id": key})},
		{"get_details", map[string]any{"source_ref": legacy, "detail_params": params}},
		{"get_details", map[string]any{"source_refs": []models.SourceRef{live, legacy}, "detail_params": params}},
		{"get_details", map[string]any{"source_ref": models.SourceRef{Source: "google_hotels", Namespace: "ghotels", ID: key}, "detail_params": params}},
		{"get_details", map[string]any{"detail_id": id, "compare_providers": true}},
	} {
		text, _, failed := callTool(t, s, tc.tool, tc.args)
		if !failed || !strings.Contains(text, "ghotels") {
			t.Errorf("%s did not reject removed selector: %s", tc.tool, text)
		}
	}
	if calls.Load() != 0 {
		t.Errorf("triggered %d searches or lookups", calls.Load())
	}
}
