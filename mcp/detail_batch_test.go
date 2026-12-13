package mcp

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

func TestBatchDetailsOrderBoundAndDedup(t *testing.T) {
	t.Setenv(smartToolModeEnv, "core")
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	s := NewServer()
	old := googleEntityDetails
	t.Cleanup(func() { googleEntityDetails = old })
	var calls, active, high atomic.Int32
	googleEntityDetails = func(ctx context.Context, key string, o hotels.HotelPriceOpts) (map[string]any, error) {
		if sources.ContextKey(ctx) != "google_hotels" || o.Currency != "USD" {
			t.Error("lost request constraints")
		}
		calls.Add(1)
		n := active.Add(1)
		defer active.Add(-1)
		for v := high.Load(); v < n && !high.CompareAndSwap(v, n); v = high.Load() {
		}
		time.Sleep(10 * time.Millisecond)
		return map[string]any{"description": strings.Repeat("x", 7500), "check_in": o.CheckIn, "price": 317.29}, nil
	}
	ref := models.SourceRef{Source: "google_hotels", Namespace: googleEntityNS, ID: "ChYInb3Dn7D48odRGgovbS8wODBteGw4EAE"}
	var ids []string
	for i := range 8 {
		ids = append(ids, s.saveDetail(map[string]any{"source_refs": []models.SourceRef{ref}, "detail_params": map[string]any{"category": "hotels", "check_in": futureDateAfter(30 + i), "check_out": futureDateAfter(35 + i), "adults": 2}}))
	}
	ids = append(ids, "d_"+strings.Repeat("0", 32), ids[0])
	got := getDetailsRequest(t, s, map[string]any{"detail_ids": ids, "sources": []string{"google_hotels"}, "force_refresh": true}, "partial")
	if calls.Load() != 8 || high.Load() > 3 || high.Load() < 2 || active.Load() != 0 || got["truncated"] != true || argInt(got, "ok_count", 0) != 9 || argInt(got, "unique_count", 0) != 9 || encodedSize(got) >= replyBudget {
		t.Fatalf("calls=%d active=%d high=%d ok=%v unique=%v bytes=%d", calls.Load(), active.Load(), high.Load(), got["ok_count"], got["unique_count"], encodedSize(got))
	}
	rows := got["items"].([]any)
	if len(rows) != len(ids) {
		t.Fatal(len(rows))
	}
	for i, v := range rows {
		row := v.(map[string]any)
		if row["detail_id"] != ids[i] || argInt(row, "index", -1) != i {
			t.Fatalf("order at %d", i)
		}
		if i == 8 {
			if row["status"] != "expired" {
				t.Fatal(row["status"])
			}
			continue
		}
		if row["status"] != "ok" || !strings.Contains(fmt.Sprint(row["results"]), "317.29") {
			t.Fatalf("lost price %d", i)
		}
	}
	items := []any{map[string]any{"detail_id": ids[0]}, map[string]any{"detail_id": ids[1], "sources": []string{"pricewin"}}, map[string]any{"detail_ids": ids}, map[string]any{"source_ref": ref, "check_in": futureDateAfter(7), "check_out": futureDateAfter(8)}}
	got = getDetailsRequest(t, s, map[string]any{"items": items, "sources": []string{"google_hotels"}}, "partial")
	if argInt(got, "ok_count", 0) != 2 || calls.Load() != 10 {
		t.Fatalf("scope %d (%v)", calls.Load(), got["ok_count"])
	}
}

func TestBatchDetailsRejectInvalidAndCancelled(t *testing.T) {
	s := NewServer()
	for _, args := range []map[string]any{
		{"items": []any{}}, {"items": true}, {"detail_ids": make([]string, 11)}, {"detail_ids": []string{"x"}, "items": []any{}},
		{"detail_ids": []string{"x"}, "check_in": futureDateAfter(5)}, {"items": []any{map[string]any{"detail_id": "y"}}, "max_price_age": -5},
	} {
		if _, _, err := s.batchDetails(context.Background(), args); err == nil {
			t.Fatal("accepted invalid envelope")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := s.batchDetails(ctx, map[string]any{"detail_ids": []string{"a", "b"}}); err != context.Canceled {
		t.Fatal(err)
	}
}

func TestBatchDetailsOffersFitWithoutDroppingLegs(t *testing.T) {
	offer := map[string]any{"price": 135.17, "legs": []any{"A", "B", "C", "D"}, "policy": strings.Repeat("x", 230)}
	list := make([]any, 60)
	for i := range list {
		list[i] = offer
	}
	row := map[string]any{"status": "ok", "results": []any{map[string]any{"details": map[string]any{"offers": list}}}}
	got := fitDetailItem(row, 760)
	read := func(m map[string]any) []any {
		return m["results"].([]any)[0].(map[string]any)["details"].(map[string]any)["offers"].([]any)
	}
	if encodedSize(got) > 760 || got["truncated"] != true || len(read(row)) != 60 || len(read(got)[0].(map[string]any)["legs"].([]any)) != 4 {
		t.Fatal("incomplete itinerary or mutated duplicate")
	}
}

func TestBatchDetailsRoutedBudget(t *testing.T) {
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	items := make([]any, 10)
	for i := range items {
		items[i] = map[string]any{"category": "flights", "source_ref": map[string]any{"source": "go2trip", "id": "test", "url": "https://example.com/" + strings.Repeat("x", 5100)}}
	}
	call := callGroundTool(t, "travel", map[string]any{"intent": "get_details", "params": map[string]any{"items": items}})
	assertUnderPromise(t, call)
	if call.isError || argInt(replyBody(t, call), "count", 0) != 10 || call.structured["params"] != nil {
		t.Fatalf("router size=%d, err=%.100s", call.size, call.errText)
	}
}
