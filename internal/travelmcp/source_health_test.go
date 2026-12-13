package travelmcp

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/providers"
)

func TestSourceHealthEntry(t *testing.T) {
	for _, tc := range []struct {
		status, health string
		recorded       bool
	}{
		{models.StatusOK, "ok", true}, {models.StatusTimeout, "timeout", true},
		{models.StatusPartial, "partial", true}, {models.StatusError, "error", true},
		{models.StatusSkipped, "", false}, {models.StatusDisabled, "", false},
		{models.StatusNotConfigured, "", false},
	} {
		entry, recorded := sourceHealthEntry("12go", "ground", 25*time.Millisecond, &models.ProviderStatus{Status: tc.status, Results: 3})
		wantClass := ""
		if tc.health == "error" || tc.health == "timeout" {
			wantClass = tc.status
		}
		if recorded != tc.recorded || (recorded && (entry.Status != tc.health || entry.LatencyMs != 25 || entry.Results != 3 || entry.ErrorClass != wantClass)) {
			t.Errorf("%s: recorded=%v entry=%+v", tc.status, recorded, entry)
		}
	}
}

func TestSourceSearchWritesHealthBeforeReturning(t *testing.T) {
	fixtureSource(t, "openbnb", map[string]func(map[string]any) any{
		"airbnb_search": func(map[string]any) any { return map[string]any{"searchResults": []any{}} },
	})
	_, status := SearchHotels(context.Background(), "openbnb", hotelRequest())
	if status.Status != models.StatusOK {
		t.Fatalf("search status: %+v", status)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	entries, err := providers.ReadHealthLog(filepath.Join(home, ".trvl"), 0)
	if err != nil || len(entries) != 1 || entries[0].Provider != "openbnb" || entries[0].Status != "ok" {
		t.Fatalf("missing source observation: %+v (%v)", entries, err)
	}
}

func TestSourceHealthTracksLimitedHotelResults(t *testing.T) {
	for _, tc := range []struct {
		source string
		tool   string
		reply  map[string]any
		want   int
	}{
		{
			source: "openbnb", tool: "airbnb_search", want: 2,
			reply: map[string]any{
				"searchResults": []any{
					map[string]any{"id": "11", "name": "Condo A"},
					map[string]any{"id": "22", "name": "Condo B"},
				},
				"autoPagination": map[string]any{"stopReason": "target_reached", "nextCursor": "next"},
			},
		},
		{
			source: "pricewin", tool: "search_hotels_live", want: 1,
			reply: map[string]any{
				"status": "completed", "hasMore": true,
				"hotels": []any{map[string]any{
					"name": "Hotel A", "location": "One Street",
					"prices": map[string]any{"agoda": map[string]any{"price": 100, "currency": "USD", "url": "https://agoda.com/offer"}},
				}},
			},
		},
	} {
		t.Run(tc.source, func(t *testing.T) {
			fixtureSource(t, tc.source, map[string]func(map[string]any) any{
				tc.tool: func(map[string]any) any { return tc.reply },
			})
			req := hotelRequest()
			req.MaxPages, req.TargetResults = 1, tc.want
			rows, status := SearchHotels(context.Background(), tc.source, req)
			if status.Status != models.StatusPartial || status.Results != tc.want || len(rows) != tc.want {
				t.Fatalf("search status: %+v, %d results", status, len(rows))
			}
			dir, err := providers.HealthLogDir()
			if err != nil {
				t.Fatal(err)
			}
			entries, err := providers.ReadHealthLog(dir, 0)
			if err != nil || len(entries) != 1 || entries[0].Status != "partial" || entries[0].ErrorClass != "" {
				t.Fatalf("partial entry: %+v (%v)", entries, err)
			}
			h := providers.HealthSummary(dir)[tc.source]
			if h.TotalCalls != 1 || h.PartialCount != 1 || h.SuccessCount != 0 || h.ErrorCount != 0 || h.LastFailure != "" ||
				h.LastError != "" || h.UsableRate != 1 || h.TotalResults != tc.want || h.LastResults != tc.want {
				t.Fatalf("limited results misreported: %+v", h)
			}
		})
	}
}
