package mcp

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/detailcache"
	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestGetDetailsPricePolicyKeepsSelectedReference(t *testing.T) {
	t.Setenv(smartToolModeEnv, "core")
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	s := NewServer()
	in, out := futureDateAfter(30), futureDateAfter(33)
	ref := models.SourceRef{Source: "hotelscombined", Namespace: "hotelscombined_hotel", ID: "321",
		URL: fmt.Sprintf("https://www.hotelscombined.com/hotels/Grand,City-p1-h321-details/%s/%s/2adults?fs=providers%%3D~Agoda.com", in, out)}
	params := map[string]any{"category": "hotels", "check_in": in, "check_out": out, "adults": 2}
	captured := time.Now().Add(-15 * time.Minute).UTC().Format(time.RFC3339)
	id := s.saveDetail(map[string]any{"source_refs": []models.SourceRef{ref}, "detail_params": params, "captured_at": captured, "search_snapshot": map[string]any{"name": "Grand", "price": 80}})
	old := sourceHotelDetailsFunc
	t.Cleanup(func() { sourceHotelDetailsFunc = old })
	sourceHotelDetailsFunc = func(ctx context.Context, source, kind string, args map[string]any) (any, error) {
		p := detailcache.PricePolicyFrom(ctx)
		if source != "hotelscombined" || args["url"] != ref.URL || !p.ForceRefresh || !p.StaleIfError || p.MaxAge != 30*time.Second {
			t.Errorf("unexpected provider lookup: %+v %+v", args, p)
		}
		return map[string]any{"search_offers_status": "stale_if_error", "cache_age_seconds": 130, "price_verified_at": captured}, nil
	}
	for _, input := range []map[string]any{
		{"detail_id": id},
		{"source_ref": ref, "detail_params": params},
	} {
		input["force_refresh"], input["stale_if_error"], input["max_price_age"] = true, true, 30
		got := getDetailsRequest(t, s, input, "partial")
		if trip := got["detail_params"].(map[string]any); trip["max_price_age"] != nil || trip["force_refresh"] != nil || trip["stale_if_error"] != nil {
			t.Errorf("stored transient policy: %+v", trip)
		}
		if input["detail_id"] != nil {
			if argInt(got, "cache_age_seconds", 0) < 900 {
				t.Errorf("age of card reset by reading ID: %#v", got)
			}
		} else if got["cache_age_seconds"] != nil {
			t.Error("fabricated card age on stateless request")
		}
		row := got["results"].([]any)[0].(map[string]any)
		if row["status"] != "stale" || argInt(row["details"].(map[string]any), "cache_age_seconds", 0) != 130 {
			t.Errorf("lost price warning/age: %+v", row)
		}
	}
	for _, args := range []map[string]any{{"detail_id": id, "max_price_age": -1}, {"source_ref": ref, "detail_params": map[string]any{"force_refresh": true}}} {
		if _, _, failed := callTool(t, s, "get_details", args); !failed {
			t.Errorf("invalid age/scope accepted: %+v", args)
		}
	}
}

func TestGetDetailsComparisonSurvivesCompaction(t *testing.T) {
	comparison := map[string]any{"rates": []string{strings.Repeat("c", 17000)}}
	body := map[string]any{"provider_comparison": comparison}
	sources := []map[string]any{{"details": map[string]any{"rooms": []string{strings.Repeat("r", 21000), strings.Repeat("s", 21000)}}}}
	blocks, raw, err := detailReply(body, "partial", "Details", sources)
	if err != nil {
		t.Fatal(err)
	}
	got := raw.(map[string]any)
	if got["provider_comparison"] == nil || got["truncated"] != true || encodedSize(ToolCallResult{Content: blocks, StructuredContent: got}) >= replyBudget {
		t.Fatal("comparison lost or oversized result")
	}
}

func TestGetDetailsComparisonPreservesScopedHotelsCombinedLink(t *testing.T) {
	selected := models.SourceRef{Source: "hotelscombined", ID: "321", Namespace: "hotelscombined_hotel", URL: directCombinedURL + "?fs=providers%3D~Booking.com"}
	comparison := selected
	comparison.URL = directCombinedURL
	targets, conflict := detailTargets([]models.SourceRef{selected, comparison})
	if conflict || len(targets) != 1 || targets[0] != selected {
		t.Errorf("comparison replaced the selected offer scope: %+v", targets)
	}
}
