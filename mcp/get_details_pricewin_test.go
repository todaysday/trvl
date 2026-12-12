package mcp

import (
	"context"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

func TestGetDetailsPriceWinReads(t *testing.T) {
	t.Setenv(smartToolModeEnv, "core")
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	old := sourceHotelDetailsFunc
	t.Cleanup(func() { sourceHotelDetailsFunc = old })
	in, out := futureDateAfter(25), futureDateAfter(28)
	s := NewServer()
	ref := models.SourceRef{Source: "pricewin", Namespace: "opentravel", ID: "h"}
	refs := []models.SourceRef{ref, {Source: "pricewin", Namespace: "booking", URL: directBookingURL}, {Source: "google_hotels", ID: "other"}}
	params := map[string]any{"check_in": in, "check_out": out}
	id := s.saveDetail(map[string]any{"source_refs": refs, "detail_params": params})
	if id == "" {
		t.Fatal("expected cached detail")
	}
	var calls atomic.Int32
	sourceHotelDetailsFunc = func(ctx context.Context, source, kind string, p map[string]any) (any, error) {
		calls.Add(1)
		if source != "pricewin" || sources.ContextKey(ctx) != source {
			t.Errorf("unexpected source %s", source)
		}
		switch kind {
		case "info":
			return map[string]any{"property": map[string]any{"id": "h", "photos": []string{"gallery"}}, "roomTypes": []any{}}, nil
		case "cancellation_policy":
			if p["check_in"] != in || p["id"] != "h" {
				t.Errorf("lost policy parameters %+v", p)
			}
			return map[string]any{"ratePlanId": "r", "nonRefundable": false, "computedDeadline": nil}, nil
		case "compare_link":
			if p["url"] != directBookingURL || p["check_in"] != in || p["check_out"] != out || !reflect.DeepEqual(p["children_ages"], []int{5}) {
				t.Errorf("lost comparison parameters %+v", p)
			}
			return map[string]any{"currency": "PHP"}, nil
		default:
			t.Errorf("unexpected operation %s", kind)
			return nil, nil
		}
	}
	for _, tc := range []struct {
		args  map[string]any
		field string
	}{
		{map[string]any{"source_ref": ref}, "property"},
		{map[string]any{"source_ref": ref, "check_in": in, "rate_plan_id": "r"}, "nonRefundable"},
		{map[string]any{"detail_id": id, "rate_plan_id": "r"}, "computedDeadline"},
		{map[string]any{"source_refs": refs, "detail_params": params, "rate_plan_id": "r"}, "ratePlanId"},
		{map[string]any{"compare_url": directBookingURL, "detail_params": params, "children_ages": []int{5}}, "currency"},
	} {
		calls.Store(0)
		reply := getDetailsRequest(t, s, tc.args, "ok")
		rows := reply["results"].([]any)
		details := rows[0].(map[string]any)["details"].(map[string]any)
		if _, ok := details[tc.field]; !ok || len(rows) != 1 || calls.Load() != 1 {
			t.Fatalf("lost result or repeated call for %+v, reply %+v", tc.args, reply)
		}
	}
	getDetailsRequest(t, s, map[string]any{"source_ref": ref, "check_in": in, "rate_plan_id": "another"}, "error")
	getDetailsRequest(t, s, map[string]any{"source_ref": models.SourceRef{Source: "pricewin", Namespace: "opentravel", ID: "another"}}, "error")
	calls.Store(0)
	for _, args := range []map[string]any{
		{"compare_url": "https://booking.com.example.org/hotel/ph/example", "detail_params": params},
		{"compare_url": directBookingURL, "detail_params": params, "sources": []string{"booking"}},
		{"compare_url": directBookingURL, "detail_id": id},
		{"compare_url": directBookingURL},
		{"compare_url": directBookingURL, "rate_plan_id": "r", "detail_params": params},
		{"source_ref": ref, "rate_plan_id": "r"},
		{"source_ref": ref, "rate_plan_id": " ", "check_in": in},
		{"source_ref": ref, "check_in": in},
		{"source_ref": refs[1], "rate_plan_id": "r", "detail_params": params},
		{"detail_id": id, "rate_plan_id": "r", "sources": []string{"google_hotels"}},
	} {
		if _, _, failed := callTool(t, s, "get_details", args); !failed || calls.Load() != 0 {
			t.Fatalf("accepted invalid request %+v", args)
		}
	}
	second := ref
	second.ID = "other"
	getDetailsRequest(t, s, map[string]any{"source_refs": []models.SourceRef{ref, second}, "check_in": in, "rate_plan_id": "r"}, "ambiguous")
	if calls.Load() != 0 {
		t.Fatal("contacted a provider with ambiguous references")
	}
}
