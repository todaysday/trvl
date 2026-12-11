package mcp

import (
	"fmt"
	"slices"

	"github.com/MikkoParkkola/trvl/internal/sources"
)

// Each entry describes the labels exposed by a single search adapter.
// A fixed list covers its published channels, never a guarantee that they
// all have prices for a particular date, route or property.
func catalogSellers(category sources.Category, id string) ([]string, string) {
	switch id {
	case "pricewin":
		// search_hotels_live and poll_search_results also declare expedia,
		// priceline and official in hotels[].prices. Other keys are allowed.
		// Flight offers have a free-text agent, so neither list is exhaustive.
		switch category {
		case sources.Hotels:
			return []string{"Agoda", "Airbnb", "Booking.com", "Expedia", "Hotels.com", "OpenTravel", "Priceline", "Traveloka", "Trip.com", "official"}, "partial"
		case sources.Flights:
			return []string{"Agoda", "Booking.com", "Google Flights", "Kiwi.com", "Mytour.vn", "Traveloka", "Trip.com", "Vietravel Airlines"}, "partial"
		}
	case "hotelscombined":
		// Booking-site labels from the Bangkok sample. Preserve Agoda.com
		// since selected sites are sent verbatim in hotelscombined_sites.
		return []string{"Agoda.com", "Booking.com", "Centara", "Expedia", "Hotels.com", "Priceline", "Super.com"}, "partial"
	case "google_hotels":
		// Recognized partner names in hotels/rooms_parse.go. Its generic
		// parser also accepts other names and direct property offers.
		return []string{"Accor", "Agoda", "Booking.com", "Expedia", "Hilton", "Hotels.com", "Hyatt", "IHG", "KAYAK", "Marriott", "Orbitz", "Priceline", "Travelocity", "Trip.com", "trivago"}, "partial"
	case "hometogo":
		// HomeToGo also aggregates local hosts.
		return []string{"Airbnb", "Booking.com", "Vrbo"}, "partial"
	case "trivago":
		// Advertiser and deal names from the adapter and observed responses.
		return []string{"Agoda", "Booking.com", "Hotels.com"}, "partial"
	case "ghotels":
		// Only detailed rates carry a provider. Do not copy the native
		// Google parser's label set across this separate acquisition path.
		return []string{"Agoda"}, "partial"
	case "go2trip":
		return []string{"Go2Trip"}, "partial"
	case "trainline":
		return []string{"Trainline"}, "partial"
	case "openbnb", "airbnb":
		return []string{"Airbnb"}, "full"
	case "agoda":
		return []string{"Agoda"}, "full"
	case "booking":
		return []string{"Booking.com"}, "full"
	case "expedia":
		return []string{"Expedia"}, "full"
	case "afklm":
		return []string{"Air France", "KLM"}, "full"
	case "flixbus":
		// Partner services can use a different operator label.
		return []string{"FlixBus"}, "partial"
	}
	switch channelKind(id) {
	case "directory", "unavailable", "group":
		return []string{}, "unavailable"
	case "direct":
		return []string{sources.Family(id)}, "full"
	default:
		// Operators, brokers and fare partners are supplied by the search.
		return []string{}, "dynamic"
	}
}

func providersListOutputSchema() map[string]any {
	return map[string]any{
		"type":     "object",
		"required": []string{"sources", "note"},
		"properties": map[string]any{
			"monthly_sources": schemaStringArrayDesc("In-scope native rental providers for the requested dates. Pass a nonempty list as sources. No city, inventory or minimum-stay checks are made here."),
			"sources": schemaArray(map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id":       schemaStringDesc("Pass this ID as the only element of sources to restrict a search."),
					"category": schemaString(), "kind": schemaString(), "family": schemaString(),
					"configuration_status": schemaStringDesc("Local configuration, without a live availability check."),
					"search_tools":         schemaStringArrayDesc("Search tools accepting this source ID."),
					"detail_capabilities":  detailCapabilitiesSchema(),
					"sorting_capabilities": hotelSortingCapabilitiesSchema(),
					"sellers":              schemaStringArrayDesc("Known labels including agencies, marketplaces and transport operators."),
					"seller_scope":         schemaStringDesc("full for published labels, partial for known examples, dynamic when names depend on results, unavailable for non-selling entries."),
					"sellers_complete":     schemaBoolDesc("Whether the adapter's entire static set of labels is known."),
					"seller_parameter":     schemaStringDesc("Optional upstream site filter supported by this channel."),
					"modes":                schemaStringArray(), "minimum_stay": schemaString(), "search_min_nights": schemaInt(),
					"monthly_mode":          schemaStringDesc("monthly_only or mixed (also returns nightly rates)."),
					"monthly_date_eligible": schemaBoolDesc("Whether monthly rents are included for this date range. Nightly rates remain eligible on mixed sources."),
					"rental_check_out":      schemaString(), "date_eligible": schemaBool(), "max_rooms": schemaInt(), "children_input": schemaString(),
				},
			}),
			"note": schemaString(),
		},
	}
}

func providersListReply(entries []catalogEntry) ([]ContentBlock, any, error) {
	note := "Pass one source ID in sources to restrict a search."
	if len(entries) > 0 {
		note += fmt.Sprintf(" For example, use sources=[%q] with %s.", entries[0].ID, entries[0].SearchTools[0])
	}
	note += " Seller labels may identify agencies, marketplaces or operators. Only full lists cover the published set. Read observed_sellers in the search response for actual labels by source. detail_capabilities describes implemented get_details reads, not evidence that a particular offer was verified. A snapshot_only source can reopen a cached search but cannot refresh it by reference. Configuration does not verify availability. Use list_providers for optional provider extensions."
	result := map[string]any{"sources": entries, "note": note}
	if slices.ContainsFunc(entries, func(e catalogEntry) bool { return e.MonthlyMode != "" }) {
		ids := []string{}
		for _, e := range entries {
			if e.MonthlyMode != "" && (e.MonthlyEligible == nil || *e.MonthlyEligible) {
				ids = append(ids, e.ID)
			}
		}
		note += " From 22 nights pass nonempty monthly_sources as sources to search_accommodations and read monthly_alternatives. Mixed sources may also have nightly offers. A later rental_check_out assumes paying for a full month. Check each listing's minimum stay and availability."
		result["monthly_sources"], result["note"] = ids, note
	}
	// Preserve every channel. Only the duplicate JSON text may be removed
	// by the common reply budget when the full catalogue grows.
	return fitReply(entries, func(rows []catalogEntry) ([]catalogEntry, bool) {
		return rows, false
	}, func(_ []catalogEntry, _ bool) (string, any) {
		return note, result
	})
}
