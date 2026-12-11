package mcp

import (
	"context"
	"fmt"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

func TestGetDetailsTransitousOriginalReferences(t *testing.T) {
	t.Setenv(smartToolModeEnv, "core")
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	old := groundTripDetails
	t.Cleanup(func() { groundTripDetails = old })
	count := 0
	groundTripDetails = func(ctx context.Context, ref models.SourceRef) (map[string]any, error) {
		count++
		if !sources.Selected(ctx, "transitous") || ref.ID != "original-1" {
			t.Errorf("wrong scope or identity: %+v", ref)
		}
		return map[string]any{"schedule_checked": true, "fare_checked": false, "availability_checked": false}, nil
	}
	ref := models.SourceRef{Source: "transitous", Namespace: "motis_trip", Kind: "trip", ID: "original-1"}
	s := NewServer()
	args := map[string]any{"category": "ground", "source_refs": []models.SourceRef{ref, ref}, "sources": []string{"transitous"}}
	out := getDetailsRequest(t, s, args, "ok")
	if count != 1 || len(out["results"].([]any)) != 1 {
		t.Fatalf("duplicate detail calls: count=%d response=%+v", count, out)
	}
	id := s.saveDetail(map[string]any{"detail_params": map[string]any{"category": "ground"}, "source_refs": []models.SourceRef{ref}, "search_snapshot": map[string]any{"price": 0}})
	getDetailsRequest(t, NewServer(), map[string]any{"detail_id": id}, "ok")
	if count != 2 {
		t.Fatal("disk reference did not route to the same trip")
	}
	args["sources"] = []string{"12go"}
	if _, _, failed := callTool(t, s, "get_details", args); !failed || count != 2 {
		t.Fatal("source selection widened")
	}
}

func TestGetDetailsTransportUnsupportedAndBounded(t *testing.T) {
	old := groundTripDetails
	t.Cleanup(func() { groundTripDetails = old })
	count := 0
	groundTripDetails = func(context.Context, models.SourceRef) (map[string]any, error) {
		count++
		return map[string]any{"fare_checked": false}, nil
	}
	var refs []models.SourceRef
	for i := 0; i < 10; i++ {
		refs = append(refs, models.SourceRef{Source: "transitous", Namespace: "motis_trip", Kind: "trip", ID: fmt.Sprintf("trip-%d", i)})
	}
	refs = append(refs, models.SourceRef{Source: "12go", ID: "quote"})
	out := getDetailsRequest(t, NewServer(), map[string]any{"category": "ground", "source_refs": refs}, "partial")
	if count != 8 || out["detail_references_omitted"] != float64(2) {
		t.Fatalf("unbounded lookup: %d %+v", count, out)
	}
	getDetailsRequest(t, NewServer(), map[string]any{"category": "flights", "source_ref": models.SourceRef{Source: "pricewin", ID: "offer"}}, "unsupported")
	if count != 8 {
		t.Fatal("unsupported flight caused ground request")
	}
}

func TestFlightPriceInsightIsDiscoverableWithoutNewCoreTool(t *testing.T) {
	t.Setenv(smartToolModeEnv, "core")
	s := NewServer()
	if s.handlers["get_flight_price_insight"] == nil || toolRegistered(s.tools, "get_flight_price_insight") {
		t.Fatal("insight should be internally callable without expanding core tools")
	}
	_, out, failed := callTravel(t, s, map[string]any{"intent": "get_flight_price_insight", "action": "describe"})
	if failed || out == nil {
		t.Fatalf("insight cannot be discovered: %+v", out)
	}
	_, _, failed = callTool(t, s, "get_flight_price_insight", map[string]any{"origin": "MNL", "destination": "CEB", "departure_date": "2027-01-01", "sources": []string{"google_flights"}})
	if !failed {
		t.Fatal("insight ignored a disjoint source selection")
	}
}
