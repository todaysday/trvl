package travelmcp

import (
	"context"
	"fmt"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestOpenBNBWideThenIntervals(t *testing.T) {
	req := hotelRequest()
	req.MinPrice, req.MaxPrice = 45.1, 50.2
	calls := 0
	fixtureSource(t, "openbnb", map[string]func(map[string]any) any{"airbnb_search": func(args map[string]any) any {
		calls++
		bounds := [][2]float64{{45.1, 50.2}, {45.1, 50.2}, {45.1, 50.2}, {45.1, 47.1}, {47.1, 49.1}, {49.1, 50.2}}
		if calls > len(bounds) {
			t.Fatalf("extra call %d", calls)
		}
		b := bounds[calls-1]
		if args["minPrice"] != b[0] || args["maxPrice"] != b[1] {
			t.Errorf("call %d bounds: %v", calls, args)
		}
		if calls > 1 && calls <= 3 && args["cursor"] != fmt.Sprintf("c%d", calls-1) {
			t.Errorf("cursor: %v", args)
		}
		if calls > 3 && args["cursor"] != nil {
			t.Errorf("interval must start at first page: %v", args)
		}
		row := func(id int) any { return map[string]any{"id": fmt.Sprint(id), "name": "Home"} }
		var rows []any
		if calls <= 3 {
			for i := (calls - 1) * 70; i < min(calls*70, 208); i++ {
				rows = append(rows, row(i))
			}
		} else {
			// 357 narrow IDs, 183 overlapping wide, union 382.
			for i := 25 + (calls-4)*119; i < 25+(calls-3)*119; i++ {
				rows = append(rows, row(i))
			}
		}
		auto := map[string]any{"pagesFetched": 5, "stopReason": "completed"}
		if calls < 3 {
			auto["stopReason"] = "page_limit"
			auto["nextCursor"] = fmt.Sprintf("c%d", calls)
		}
		return map[string]any{"searchResults": rows, "autoPagination": auto}
	}})
	rows, status, _ := SearchHotelsWithMetadata(context.Background(), "openbnb", req)
	if calls != 6 || len(rows) != 382 || status.Status != models.StatusOK {
		t.Fatalf("calls=%d rows=%d status=%+v", calls, len(rows), status)
	}
}

func TestOpenBNBStopsAtExplicitPageLimit(t *testing.T) {
	req := hotelRequest()
	req.MinPrice, req.MaxPrice, req.MaxPages = 10, 20, 5
	calls := 0
	fixtureSource(t, "openbnb", map[string]func(map[string]any) any{"airbnb_search": func(args map[string]any) any {
		calls++
		return map[string]any{"searchResults": []any{map[string]any{"id": "1", "name": "Home"}}, "autoPagination": map[string]any{"pagesFetched": 5, "stopReason": "page_limit", "nextCursor": "next"}}
	}})
	rows, status, _ := SearchHotelsWithMetadata(context.Background(), "openbnb", req)
	if calls != 1 || len(rows) != 1 || status.Status != models.StatusPartial {
		t.Fatalf("calls=%d rows=%d status=%+v", calls, len(rows), status)
	}
}

func TestOpenBNBIntervalStopsOnPaginationFailure(t *testing.T) {
	for _, mode := range []string{"missing", "repeat", "malformed", "error", "page_failed"} {
		t.Run(mode, func(t *testing.T) {
			req := hotelRequest()
			req.MinPrice, req.MaxPrice = 10, 16
			calls := 0
			fixtureSource(t, "openbnb", map[string]func(map[string]any) any{"airbnb_search": func(args map[string]any) any {
				calls++
				if calls == 1 {
					return map[string]any{"searchResults": []any{map[string]any{"id": "wide", "name": "Home"}}, "autoPagination": map[string]any{"pagesFetched": 15, "stopReason": "completed"}}
				}
				if mode == "malformed" {
					return map[string]any{"searchResults": "invalid"}
				}
				if mode == "error" {
					return map[string]any{"ok": false}
				}
				auto := map[string]any{"pagesFetched": 1, "stopReason": "page_limit"}
				if mode == "repeat" {
					auto["nextCursor"] = "same"
				}
				if mode == "page_failed" {
					auto["stopReason"] = "page_failed"
				}
				return map[string]any{"searchResults": []any{map[string]any{"id": "interval", "name": "Home"}}, "autoPagination": auto}
			}})
			rows, status, _ := SearchHotelsWithMetadata(context.Background(), "openbnb", req)
			wantCalls, wantRows := 2, 2
			if mode == "repeat" {
				wantCalls = 3
			}
			if mode == "malformed" || mode == "error" {
				wantRows = 1
			}
			if calls != wantCalls || len(rows) != wantRows || status.Status != models.StatusPartial {
				t.Fatalf("calls=%d rows=%d status=%+v", calls, len(rows), status)
			}
		})
	}
}

func TestOpenBNBPreservesDistinctRates(t *testing.T) {
	req := hotelRequest()
	req.MinPrice, req.MaxPrice = 10, 14
	calls := 0
	fixtureSource(t, "openbnb", map[string]func(map[string]any) any{"airbnb_search": func(args map[string]any) any {
		calls++
		price := 100
		if calls == 3 {
			price = 110
		}
		row := map[string]any{"id": "one", "name": "Home", "pricing": map[string]any{"stayTotal": price, "currency": "USD", "checkin": req.CheckIn, "checkout": req.CheckOut}, "availability": map[string]any{"matchType": "exact_dates"}}
		pages := 1
		if calls == 1 {
			pages = 15
		}
		return map[string]any{"searchResults": []any{row}, "autoPagination": map[string]any{"pagesFetched": pages, "stopReason": "completed"}}
	}})
	rows, status, _ := SearchHotelsWithMetadata(context.Background(), "openbnb", req)
	if calls != 3 || status.Status != models.StatusOK || len(rows) != 1 || len(rows[0].Sources) != 2 || rows[0].Sources[0].TotalPrice != 100 || rows[0].Sources[1].TotalPrice != 110 {
		t.Fatalf("calls=%d rows=%+v status=%+v", calls, rows, status)
	}
}

func TestOpenBNBNarrowSaturation(t *testing.T) {
	req := hotelRequest()
	req.MinPrice, req.MaxPrice = 45, 47
	calls := 0
	fixtureSource(t, "openbnb", map[string]func(map[string]any) any{"airbnb_search": func(args map[string]any) any {
		calls++
		return map[string]any{"searchResults": []any{map[string]any{"id": "one", "name": "Home"}}, "autoPagination": map[string]any{"pagesFetched": 15, "stopReason": "completed"}}
	}})
	rows, status, _ := SearchHotelsWithMetadata(t.Context(), "openbnb", req)
	if calls != 1 || len(rows) != 1 || status.Status != models.StatusPartial {
		t.Fatal(calls, len(rows), status)
	}
}
