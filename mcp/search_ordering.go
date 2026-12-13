package mcp

import (
	"slices"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

type hotelOrderRequest struct {
	sort, direction             string
	dated, defaulted, googleRPC bool
}

type hotelSearchOrdering struct {
	sources.HotelOrdering
	Defaulted      bool   `json:"defaulted,omitempty"`
	ProviderStatus string `json:"provider_status"`
}

// Use actual source outcomes, never the configured catalogue: a skipped source
// did not apply an order. Partial results retain their incomplete status.
func (c *searchCapture) addHotelOrdering(body map[string]any, budget int) {
	if c.ordering == nil {
		return
	}
	statuses, _ := body["provider_statuses"].([]any)
	bySource := map[string]hotelSearchOrdering{}
	for _, raw := range statuses {
		status, _ := raw.(map[string]any)
		value := argString(status, "status")
		switch value {
		case "ok", models.StatusCheckedHit, models.StatusCheckedNoHit, models.StatusPartial:
		default:
			continue
		}
		ids, err := sources.Normalize([]string{argString(status, "id")}, sources.Hotels)
		if err != nil || len(ids) != 1 {
			continue
		}
		id := ids[0]
		// An ordinary Google discovery may have fallen back to HTML after
		// a schema change. Report the route that supplied the rows.
		rpc := c.ordering.googleRPC
		if id == "google_hotels" {
			switch argString(status, "reason") {
			case "google_filtered_batch":
				rpc = true
			case "page_limit":
				rpc = false
			default:
				rpc = rpc && value == models.StatusPartial
			}
		}
		bySource[id] = hotelSearchOrdering{
			HotelOrdering: sources.HotelOrderingFor(id, c.ordering.sort, c.ordering.direction, sources.HotelOrderingContext{Dated: c.ordering.dated, GoogleRPC: rpc}),
			Defaulted:     c.ordering.defaulted, ProviderStatus: value,
		}
	}
	if len(bySource) == 0 {
		return
	}
	// The wrapper preserves ranked rows and references. If the reply is full,
	// include a deterministic subset and flag missing ordering coverage.
	ids := make([]string, 0, len(bySource))
	for id := range bySource {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	shown := map[string]hotelSearchOrdering{}
	for _, id := range ids {
		shown[id] = bySource[id]
		if encodedSize(shown)+len(`,"ordering_by_source":`) > budget {
			delete(shown, id)
			body["ordering_metadata_partial"] = true
		}
	}
	if len(shown) > 0 {
		body["ordering_by_source"] = shown
	}
}
