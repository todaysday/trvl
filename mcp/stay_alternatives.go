package mcp

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
	"github.com/MikkoParkkola/trvl/internal/travelmcp"
)

// Mixed searches already retain their independent providers. A Google-only
// request must stay Google-only. Offer a separately selectable, equivalent
// request only if all of its constraints survive a change of provider.
func staySuggestions(ctx context.Context, tool string, args map[string]any, r *models.HotelSearchResult, opts hotels.HotelSearchOptions) []Suggestion {
	usual := hotelSuggestions(r, opts)
	selected := opts.Sources
	if len(selected) == 0 {
		selected = sources.From(ctx)
	}
	if len(selected) != 1 || selected[0] != "google_hotels" || len(r.Hotels) > 0 || len(opts.Brands) > 0 || opts.SpecialOffers || opts.GooglePin != nil {
		return usual
	}
	failed := false
	for _, p := range r.ProviderStatuses {
		if p.ID == "google_hotels" {
			switch p.Status {
			case models.StatusRateLimited, models.StatusTimeout, models.StatusFailed, models.StatusError:
				failed = true
			}
		}
	}
	if !failed {
		return usual
	}
	var choices []string
	for _, name := range []string{"trivago", "pricewin", "hotelscombined", "openbnb"} {
		if name != "trivago" && !travelmcp.Enabled(name) {
			continue
		}
		fields := searchFilters(sources.Hotels, name)
		compatible := true
		for key := range args {
			switch key {
			case "sources", "currency", "compact", "guests", "adults", "check_in", "check_out", "location", "sort", "sort_order", "max_candidates", "max_offers", "include_candidates", "include_unmatched", "max_pages":
				continue
			case "rooms":
				if opts.Rooms <= 1 {
					continue
				}
			case "force_refresh", "max_price_age", "cursor", "amenities", "brands", "special_offers", "enrich_rooms", "enrich_amenities":
				compatible = false
			}
			if !slices.Contains(fields, key) {
				compatible = false
			}
		}
		if compatible {
			choices = append(choices, name)
		}
	}
	if len(choices) == 0 {
		return usual
	}
	params := maps.Clone(args)
	delete(params, "currency")
	params["sources"] = choices
	if _, specified := args["adults"]; !specified {
		params["guests"] = opts.Guests
	}
	return []Suggestion{{Action: tool, Description: "Google Hotels is unavailable. For a separate search with the same criteria, select " + strings.Join(choices, ", ") + ".", Params: params}}
}
