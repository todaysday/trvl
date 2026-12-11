package mcp

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

func TestGetDetailsRentalListings(t *testing.T) {
	t.Setenv(smartToolModeEnv, "core")
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	old := rentalListingDetails
	t.Cleanup(func() { rentalListingDetails = old })
	s := NewServer()
	var calls atomic.Int32
	url := models.SourceRef{Source: "flatio", URL: "https://www.flatio.com/rent/apartment/125151-lisbon"}
	id := models.SourceRef{Source: "flatio", ID: "125151"}
	withID := url
	withID.ID = id.ID
	rentalListingDetails = func(ctx context.Context, ref models.SourceRef, opts hotels.RentalDetailOptions) (map[string]any, error) {
		calls.Add(1)
		if sources.ContextKey(ctx) != "flatio" || ref != withID {
			t.Errorf("lost source or opaque ID %+v", ref)
		}
		return map[string]any{"name": "Central", "availability_checked": false}, nil
	}
	refs := []models.SourceRef{url, id, url}
	key := s.saveDetail(map[string]any{"source_refs": refs, "detail_params": map[string]any{
		"check_in": futureDateAfter(25), "check_out": futureDateAfter(49),
	}})
	for _, args := range []map[string]any{{"source_refs": refs}, {"detail_id": key}, {"source_ref": withID}} {
		calls.Store(0)
		result := getDetailsRequest(t, s, args, "ok")
		rows := result["results"].([]any)
		facts := rows[0].(map[string]any)["details"].(map[string]any)
		if calls.Load() != 1 || len(rows) != 1 || facts["availability_checked"] != false {
			t.Fatalf("expected one undated listing, got %+v", result)
		}
	}
	calls.Store(0)
	getDetailsRequest(t, s, map[string]any{"source_ref": id}, "unsupported")
	getDetailsRequest(t, s, map[string]any{"source_ref": models.SourceRef{Source: "flatio", URL: "https://www.flatio.com/search"}}, "unsupported")
	getDetailsRequest(t, s, map[string]any{"source_refs": []models.SourceRef{url, {Source: "flatio", ID: "456"}}}, "ambiguous")
	getDetailsRequest(t, s, map[string]any{"source_refs": []models.SourceRef{url, {Source: "flatio", URL: "https://www.flatio.com/rent/apartment/456-lisbon"}}}, "ambiguous")
	if calls.Load() != 0 {
		t.Fatal("contacted a provider with an ambiguous or missing listing")
	}
	rentalListingDetails = func(context.Context, models.SourceRef, hotels.RentalDetailOptions) (map[string]any, error) {
		return nil, hotels.ErrNoRentalFacts
	}
	getDetailsRequest(t, s, map[string]any{"source_ref": url}, "unsupported")
}
