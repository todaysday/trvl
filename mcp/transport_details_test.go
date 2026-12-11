package mcp

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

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

func TestGetDetailsSwissAndRegioJetPersistContextAndScope(t *testing.T) {
	t.Setenv(smartToolModeEnv, "core")
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	swiss := models.SourceRef{Source: "swiss_transport", Namespace: "swiss_transport_trip", Kind: "trip", ID: "original-trip", URL: "https://transport.opendata.ch/v1/trip?date=2026-12-12&id=original-trip"}
	regiojet := models.SourceRef{Source: "regiojet", Namespace: "regiojet_route", Kind: "route", ID: "8898869778", URL: "https://brn-ybus-pubapi.sa.cz/restapi/routes/8898869778/simple?currency=EUR&fromStationId=372825000&tariffs=REGULAR&toStationId=3088864001"}
	old := groundTripDetails
	t.Cleanup(func() { groundTripDetails = old })
	calls := map[string]int{}
	groundTripDetails = func(ctx context.Context, ref models.SourceRef) (map[string]any, error) {
		calls[ref.Source]++
		if !sources.Selected(ctx, ref.Source) || ref != swiss && ref != regiojet {
			t.Errorf("lost source scope/original URL context: %+v", ref)
		}
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 15*time.Second {
			t.Error("single lookup is not bounded")
		}
		priced := ref.Source == "regiojet"
		return map[string]any{"schedule_checked": true, "fare_checked": priced, "availability_checked": priced, "ticket_conditions_checked": priced, "fresh_price": 11.2}, nil
	}
	s := NewServer()
	id := s.saveDetail(map[string]any{
		"detail_params": map[string]any{"category": "ground", "adults": 3},
		"source_refs":   []models.SourceRef{swiss, regiojet}, "search_snapshot": map[string]any{"price": 10.5, "currency": "EUR"},
	})
	out := getDetailsRequest(t, NewServer(), map[string]any{"detail_id": id}, "ok")
	summary := out["verification_summary"].(map[string]any)
	if calls[swiss.Source] != 1 || calls[regiojet.Source] != 1 || summary["schedule_references_checked"] != float64(2) || summary["fare_references_checked"] != float64(1) || summary["availability_references_checked"] != float64(1) || summary["ticket_conditions_references_checked"] != float64(1) {
		t.Fatalf("wrong mixed provider verification: calls=%+v out=%+v", calls, out)
	}
	if out["search_snapshot"].(map[string]any)["price"] != 10.5 || strings.Contains(out["message"].(string), "No fares") {
		t.Fatalf("snapshot was repriced or fresh quotes denied: %+v", out)
	}
	out = getDetailsRequest(t, NewServer(), map[string]any{"detail_id": id, "sources": []string{"swiss_transport"}}, "ok")
	if calls[swiss.Source] != 2 || calls[regiojet.Source] != 1 || out["verification_summary"].(map[string]any)["fare_references_checked"] != float64(0) {
		t.Fatalf("source restriction leaked a priced provider: calls=%+v out=%+v", calls, out)
	}
}

func TestGetDetailsTransportKeepsDistinctDaysAndSegments(t *testing.T) {
	old := groundTripDetails
	t.Cleanup(func() { groundTripDetails = old })
	calls := 0
	groundTripDetails = func(_ context.Context, ref models.SourceRef) (map[string]any, error) {
		calls++
		if strings.Contains(ref.URL, "2026-12-13") {
			return nil, fmt.Errorf("upstream trip unavailable on this service day")
		}
		return map[string]any{"schedule_checked": true, "fare_checked": ref.Source == "regiojet"}, nil
	}
	var refs []models.SourceRef
	for _, day := range []string{"2026-12-12", "2026-12-13"} {
		refs = append(refs, models.SourceRef{Source: "swiss_transport", Namespace: "swiss_transport_trip", Kind: "trip", ID: "same-trip", URL: "https://transport.opendata.ch/v1/trip?date=" + day + "&id=same-trip"})
	}
	for _, station := range []string{"372825000", "372825001"} {
		refs = append(refs, models.SourceRef{Source: "regiojet", Namespace: "regiojet_route", Kind: "route", ID: "8898869778", URL: "https://brn-ybus-pubapi.sa.cz/restapi/routes/8898869778/simple?currency=EUR&fromStationId=" + station + "&tariffs=REGULAR&toStationId=3088864001"})
	}
	refs = append(refs, refs[0], models.SourceRef{Source: "ns", ID: "opaque-search-id"})
	out := getDetailsRequest(t, NewServer(), map[string]any{"category": "ground", "source_refs": refs}, "partial")
	if calls != 4 || len(out["results"].([]any)) != 4 {
		t.Fatalf("service-day/segment context collapsed or duplicate was retried: calls=%d out=%+v", calls, out)
	}
	summary := out["verification_summary"].(map[string]any)
	if summary["schedule_references_checked"] != float64(3) || summary["fare_references_checked"] != float64(2) || len(out["unsupported_sources"].([]any)) != 1 {
		t.Fatalf("failed/unsupported references inflated verification: %+v", out)
	}
}
