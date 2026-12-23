package mcp

import (
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

func TestSourceFollowupsCatalogDistinguishesEstimatesAndTripData(t *testing.T) {
	s := NewServer()
	for _, tc := range []struct {
		category, source, lookup, data, absent string
	}{
		{"hotels", "housinganywhere", "property", "dated_rent_estimate", "dated_quote"},
		{"hotels", "wunderflats", "property", "dated_rent_estimate", "dated_quote"},
		{"hotels", "uniplaces", "property", "dated_quote", "dated_rent_estimate"},
		{"ground", "swiss_transport", "trip", "occupancy_forecast", "seat_availability"},
		{"ground", "regiojet", "trip", "class_fares", "final_party_total"},
		{"ground", "12go", "fare_recheck", "class_fares", "final_party_total"},
	} {
		t.Run(tc.source, func(t *testing.T) {
			rows := travelCatalog(t, s, "providers_list", map[string]any{"category": tc.category, "provider": tc.source}).Sources
			if len(rows) != 1 {
				t.Fatalf("source scope: %+v", rows)
			}
			cap := rows[0].Details
			if cap.Lookup != tc.lookup || tc.data != "" && !slices.Contains(cap.Data, tc.data) || slices.Contains(cap.Data, tc.absent) {
				t.Fatalf("incorrect direct-data capability: %+v", cap)
			}
			if tc.lookup != "snapshot_only" && len(cap.Limitations) == 0 {
				t.Fatal("source limitations omitted")
			}
			if tc.category == "ground" && rows[0].Sorting != nil {
				t.Fatal("hotel sorting advertised for transport")
			}
		})
	}
	for _, source := range []string{"housinganywhere", "wunderflats", "uniplaces", "flatio"} {
		cap := sourceDetailCapabilities(sources.Hotels, source)
		if slices.Contains(cap.Data, "dated_rent_estimate") != hotels.RentalEstimateSupported(source) || slices.Contains(cap.Data, "dated_quote") != hotels.RentalQuoteSupported(source) {
			t.Fatalf("catalog and quote dispatcher disagree for %s", source)
		}
	}
}

func TestSourceFollowupsSortingDiscoveryIsScopedAndDescribed(t *testing.T) {
	s := NewServer()
	for _, source := range []string{"flatio", "spotahome", "blueground", "wunderflats", "housinganywhere"} {
		rows := travelCatalog(t, s, "providers_list", map[string]any{"category": "hotels", "provider": source}).Sources
		if len(rows) != 1 || rows[0].Sorting == nil || !reflect.DeepEqual(*rows[0].Sorting, sources.HotelSortCapabilities(source)) {
			t.Fatalf("catalog sorting missing for %s: %+v", source, rows)
		}
	}
	got := callGroundTool(t, "travel", map[string]any{
		"intent": "list_filters", "sources": []string{"flatio", "wunderflats"},
		"params": map[string]any{"category": "hotels"},
	})
	if got.isError {
		t.Fatal(got.errText)
	}
	body := replyBody(t, got)
	bySource, _ := body["sorting_by_source"].(map[string]any)
	if len(bySource) != 2 || bySource["flatio"] == nil || bySource["wunderflats"] == nil {
		t.Fatalf("source scope lost in sorting discovery: %+v", body)
	}
	for _, tool := range []string{"search_hotels", "search_accommodations", "search_hotels_with_details"} {
		def := s.toolDefs[tool]
		props := def.OutputSchema.(map[string]any)["properties"].(map[string]any)
		if props["ordering_by_source"] == nil || props["ordering_metadata_partial"] == nil || !strings.Contains(def.Description, "ordering_by_source") {
			t.Fatalf("ordering is not discoverable for %s", tool)
		}
	}
	assertUnderPromise(t, got)
}

func TestSourceFollowupsSearchOrderingUsesActualOutcomes(t *testing.T) {
	t.Setenv("TRVL_DETAIL_CACHE_DIR", filepath.Join(t.TempDir(), "details"))
	stubHotelSearch(t, []models.HotelResult{metadataHotel()})
	stub := searchHotelsFunc
	searchHotelsFunc = func(ctx context.Context, location string, options hotels.HotelSearchOptions) (*models.HotelSearchResult, error) {
		result, err := stub(ctx, location, options)
		result.ProviderStatuses = []models.ProviderStatus{
			{ID: "flatio", Status: models.StatusCheckedHit, Results: 1},
			{ID: "wunderflats", Status: models.StatusPartial, Results: 1},
			{ID: "spotahome", Status: models.StatusCheckedNoHit},
			{ID: "blueground", Status: "failed"},
			{ID: "housinganywhere", Status: "disabled"},
		}
		return result, err
	}
	for _, tc := range []struct{ sort, sourceOrder, scope string }{
		{"newest", "newest", sources.OrderingUpstreamBeforePagination},
		{"total_price", "cheapest", sources.OrderingFetchedResults},
	} {
		args := mergeArgs(budgetHotelArgs, map[string]any{"sort": tc.sort, "enrich_rooms": false})
		for _, via := range []string{"search_hotels", "travel"} {
			request := args
			if via == "travel" {
				request = map[string]any{"intent": "search_hotels", "params": args}
			}
			got := callGroundTool(t, via, request)
			if got.isError {
				t.Fatalf("%s %s: %s", via, tc.sort, got.errText)
			}
			data, _ := json.Marshal(replyBody(t, got)["ordering_by_source"])
			var orders map[string]hotelSearchOrdering
			if err := json.Unmarshal(data, &orders); err != nil {
				t.Fatal(err)
			}
			if len(orders) != 3 || orders["flatio"].Scope != tc.scope || orders["flatio"].SourceOrder != tc.sourceOrder {
				t.Fatalf("%s %s: incorrect source order coverage %s", via, tc.sort, data)
			}
			if orders["wunderflats"].ProviderStatus != models.StatusPartial || orders["wunderflats"].Scope != sources.OrderingFetchedResults || len(orders["wunderflats"].Limitations) == 0 {
				t.Fatalf("partial fetched-only source misrepresented: %s", data)
			}
			if orders["spotahome"].ProviderStatus != models.StatusCheckedNoHit {
				t.Fatalf("empty successful query lost: %s", data)
			}
			assertUnderPromise(t, got)
			assertFullSearchSummary(t, got)
		}
	}
}

func TestSourceFollowupsOrderingBudgetDoesNotRemoveRows(t *testing.T) {
	c := searchCapture{category: sources.Hotels, ordering: &hotelOrderRequest{sort: "newest", dated: true}}
	body := map[string]any{
		"hotels": []any{map[string]any{"hotel_id": "keep-me"}},
		"provider_statuses": []any{
			map[string]any{"id": "flatio", "status": models.StatusCheckedHit},
			map[string]any{"id": "wunderflats", "status": models.StatusCheckedHit},
		},
	}
	c.addHotelOrdering(body, 1)
	if body["ordering_metadata_partial"] != true || body["ordering_by_source"] != nil || len(body["hotels"].([]any)) != 1 {
		t.Fatalf("truncated ordering metadata was not signalled or removed a row: %+v", body)
	}
	// No successful provider query means no ordering claim, even if configured.
	body = map[string]any{"provider_statuses": []any{map[string]any{"id": "flatio", "status": "failed"}}}
	c.addHotelOrdering(body, 10000)
	if body["ordering_by_source"] != nil || body["ordering_metadata_partial"] != nil {
		t.Fatalf("failed source acquired ordering metadata: %+v", body)
	}
}

func TestSourceFollowupsNativeSortOptionsReachPublicRequests(t *testing.T) {
	for _, tc := range []struct{ input, canonical, direction string }{
		{"newest", "newest", ""}, {"recent", "newest", "desc"},
		{"most_recent", "newest", "asc"}, {"popularity", "popularity", "desc"},
	} {
		args := mergeArgs(budgetHotelArgs, map[string]any{"sort": tc.input})
		if tc.direction != "" {
			args["sort_order"] = tc.direction
		}
		req, err := buildHotelSearchRequest(args)
		if err != nil || req.Options.Sort != tc.canonical || req.Options.SortOrder != tc.direction {
			t.Fatalf("native sort %s/%s lost: %+v %v", tc.input, tc.direction, req.Options, err)
		}
	}
	if _, err := buildHotelSearchRequest(mergeArgs(budgetHotelArgs, map[string]any{"sort": "newest", "sort_order": "sideways"})); err == nil {
		t.Fatal("accepted invalid native sort direction")
	}
	c := searchCapture{category: sources.Hotels}
	ctx := context.WithValue(context.Background(), captureKey{}, &c)
	captureHotels(ctx, hotelSearchRequest{CheckIn: "2027-03-01", CheckOut: "2027-04-01"}, nil)
	if c.ordering != nil {
		t.Fatal("by-name lookup claimed a sorted search")
	}
}
