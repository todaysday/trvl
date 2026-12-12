package mcp

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/MikkoParkkola/trvl/internal/ground"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
	"github.com/MikkoParkkola/trvl/internal/travelmcp"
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
		// The same Swiss trip ID can run on different service days; RegioJet
		// route IDs can cover different station segments and quote currencies.
		key := ref.Source + "\x00" + ref.Namespace + "\x00" + ref.Kind + "\x00" + ref.ID + "\x00" + ref.URL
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
	scheduleChecked, fareChecked, availabilityChecked, conditionsChecked := 0, 0, 0, 0
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	ctx = travelmcp.WithTwelveGoRechecks(ctx)
	for _, ref := range targets {
		row := map[string]any{"source_ref": ref, "status": "error"}
		lookupCtx, lookupCancel := context.WithTimeout(ctx, 15*time.Second)
		details, err := groundTripDetails(lookupCtx, ref)
		lookupCancel()
		if err != nil {
			row["error"] = err.Error()
		} else {
			row["status"], row["details"] = "ok", details
			succeeded++
			if details["schedule_checked"] == true {
				scheduleChecked++
			}
			if details["fare_checked"] == true {
				fareChecked++
			}
			if details["availability_checked"] == true {
				availabilityChecked++
			}
			if details["ticket_conditions_checked"] == true {
				conditionsChecked++
			}
		}
		rows = append(rows, row)
	}
	status := "ok"
	if succeeded == 0 {
		status = "error"
	} else if succeeded != len(rows) || len(missing) > 0 || omitted > 0 {
		status = "partial"
	}
	body["verification_summary"] = map[string]int{
		"schedule_references_checked": scheduleChecked, "fare_references_checked": fareChecked,
		"availability_references_checked": availabilityChecked, "ticket_conditions_references_checked": conditionsChecked,
	}
	return detailReply(body, status, fmt.Sprintf("Refreshed provider details for %d of %d transport references. Schedules checked: %d; fares: %d; seat availability: %d; ticket conditions: %d. Checks apply only to each reference's stated service day, segment and passenger/tariff basis. Read each result's verification flags and limitations. Any search_snapshot remains the original result.", succeeded, len(rows), scheduleChecked, fareChecked, availabilityChecked, conditionsChecked), rows)
}
