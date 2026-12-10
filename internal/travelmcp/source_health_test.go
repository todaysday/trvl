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
		{models.StatusPartial, "error", true}, {models.StatusError, "error", true},
		{models.StatusSkipped, "", false}, {models.StatusDisabled, "", false},
		{models.StatusNotConfigured, "", false},
	} {
		entry, recorded := sourceHealthEntry("12go", "ground", 25*time.Millisecond, &models.ProviderStatus{Status: tc.status, Results: 3})
		if recorded != tc.recorded || (recorded && (entry.Status != tc.health || entry.LatencyMs != 25 || entry.Results != 3 || (tc.health != "ok" && entry.ErrorClass != tc.status))) {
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
