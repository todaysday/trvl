package mcp

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/MikkoParkkola/trvl/internal/ground"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

var groundTripDetails = ground.TripDetails

func transportDetails(ctx context.Context, category sources.Category, refs []models.SourceRef, body map[string]any) ([]ContentBlock, any, error) {
	var targets []models.SourceRef
	seen, missing := map[string]bool{}, map[string]bool{}
	for _, ref := range refs {
		if category != sources.Ground || !ground.DetailSupported(ref) {
			missing[ref.Source] = true
			continue
		}
		key := ref.Source + "\x00" + ref.Namespace + "\x00" + ref.ID
		if !seen[key] {
			seen[key] = true
			targets = append(targets, ref)
		}
	}
	if len(missing) > 0 {
		body["unsupported_sources"] = slices.Sorted(maps.Keys(missing))
	}
	if len(targets) == 0 {
		return detailReply(body, "unsupported", "This transport source has no verified single-result lookup. Any search_snapshot is the original result. No fare was rechecked.", nil)
	}
	const maxTrips = 8
	omitted := max(0, len(targets)-maxTrips)
	if omitted > 0 {
		body["detail_references_omitted"] = omitted
		targets = targets[:maxTrips]
	}
	rows := make([]map[string]any, 0, len(targets))
	succeeded := 0
	for _, ref := range targets {
		row := map[string]any{"source_ref": ref, "status": "error"}
		details, err := groundTripDetails(ctx, ref)
		if err != nil {
			row["error"] = err.Error()
		} else {
			row["status"], row["details"] = "ok", details
			succeeded++
		}
		rows = append(rows, row)
	}
	status := "ok"
	if succeeded == 0 {
		status = "error"
	} else if succeeded != len(rows) || len(missing) > 0 || omitted > 0 {
		status = "partial"
	}
	return detailReply(body, status, fmt.Sprintf("Received current schedule details for %d of %d trip references. No fares, seats or ticket conditions were rechecked. Any search_snapshot remains the original result.", succeeded, len(rows)), rows)
}
