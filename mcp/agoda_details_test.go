package mcp

import (
	"context"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

func TestGetDetailsAgodaUsesOriginalIDWithoutDates(t *testing.T) {
	t.Setenv(smartToolModeEnv, "core")
	old := agodaPropertyDetails
	t.Cleanup(func() { agodaPropertyDetails = old })
	var calls int
	agodaPropertyDetails = func(ctx context.Context, ref models.SourceRef) (map[string]any, error) {
		calls++
		if ref.ID != "86662172" || !sources.Selected(ctx, "agoda") {
			t.Errorf("lost original identity or source: %+v", ref)
		}
		return map[string]any{"property_id": ref.ID, "availability_checked": false, "pricing_checked": false}, nil
	}
	ref := models.SourceRef{Source: "agoda", ID: "86662172", Kind: "property"}
	args := map[string]any{"source_refs": []models.SourceRef{ref, ref, {Source: "agoda", URL: "https://www.agoda.com/the-hoxton-charlottenburg/hotel/berlin-de.html"}}}
	out := getDetailsRequest(t, NewServer(), args, "ok")
	if calls != 1 || len(out["results"].([]any)) != 1 {
		t.Fatalf("repeated property fetch: calls=%d result=%+v", calls, out)
	}
	args["check_in"], args["check_out"] = futureDateAfter(14), futureDateAfter(17)
	getDetailsRequest(t, NewServer(), args, "ok")
	if calls != 2 {
		t.Fatal("dated parameters prevented static property lookup")
	}
	args["sources"] = []string{"booking"}
	if _, _, failed := callTool(t, NewServer(), "get_details", args); !failed || calls != 2 {
		t.Fatal("detail scope widened")
	}
}
