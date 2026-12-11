package mcp

import (
	"slices"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

// Capabilities describe a direct read implemented by this build. Individual
// responses still decide whether availability, occupancy and prices were
// actually verified. The catalog never probes a provider or opens a cached ID.
type detailCapabilities struct {
	Lookup      string   `json:"lookup"`
	Data        []string `json:"data,omitempty"`
	Limitations []string `json:"limitations,omitempty"`
}

func sourceDetailCapabilities(category sources.Category, id string) detailCapabilities {
	c := detailCapabilities{Lookup: "snapshot_only"}
	if category == sources.Ground && id == "transitous" {
		c.Lookup = "trip"
		c.Data = []string{"realtime", "schedule", "stops"}
		c.Limitations = []string{"Original trip reference required; no fare or seat availability check."}
		return c
	}
	if category != sources.Hotels {
		return c
	}
	c.Lookup = "property"
	switch id {
	case "google_hotels":
		c.Data = []string{"property", "reviews", "seller_rates"}
		c.Limitations = []string{"Partner rates support one room; a seller minimum may not identify a room category."}
	case "ghotels":
		c.Data = []string{"property", "seller_rates"}
		c.Limitations = []string{"Provider minimum rates do not establish the room type or a final checkout total."}
	case "openbnb":
		c.Data = []string{"amenities", "dated_quote", "photos", "property", "reviews"}
		c.Limitations = []string{"Children are sent as a count. Reviews are paginated; use hotel_reviews for further pages."}
	case "pricewin":
		c.Data = []string{"cancellation_policy", "link_comparison", "property", "room_offers"}
		c.Limitations = []string{"Available operations depend on the original Booking or OpenTravel reference; cancellation terms require a rate_plan_id."}
	case "hotelscombined":
		c.Data = []string{"dated_search_offers", "photos", "property"}
		c.Limitations = []string{"Dated search offers can be reused from the cache; room terms still need verification."}
	case "booking":
		c.Data = []string{"dated_rooms"}
		c.Limitations = []string{"Guest ages and room counts are forwarded; returned rooms still need matching occupancy evidence."}
	case "agoda":
		c.Data = []string{"photos", "property", "review_scores"}
		c.Limitations = []string{"Static information for the original numeric property ID; no dated price, availability or review text check."}
	default:
		if hotels.MonthlyOnlyProvider(id) || id == "flatio" {
			c.Data = []string{"amenities", "photos", "property"}
			if hotels.RentalQuoteSupported(id) {
				c.Data = append(c.Data, "dated_quote")
			}
			if id == "flatio" || id == "anyplace" {
				c.Data = append(c.Data, "reviews")
			}
			switch id {
			case "housinganywhere", "uniplaces", "spotahome", "blueground":
				c.Data = append(c.Data, "availability_calendar")
			}
			c.Limitations = []string{"Inspect checked_stay, availability_checked, room_occupancy_verified and stay_price_verified; a calendar match alone does not establish eligibility or a final total."}
			if id == "wunderflats" {
				c.Limitations = append(c.Limitations, "A group listing can describe several units; it does not confirm a specific apartment.")
			}
		} else {
			c.Lookup = "snapshot_only"
		}
	}
	slices.Sort(c.Data)
	return c
}

func detailCapabilitiesSchema() map[string]any {
	return map[string]any{
		"type": "object", "required": []string{"lookup"},
		"properties": map[string]any{
			"lookup":      schemaStringDesc("property for a direct listing lookup, trip for a direct transport lookup, snapshot_only when only a cached search result can be opened."),
			"data":        schemaStringArrayDesc("Kinds of data the implemented lookup can read when supplied by the source; not a promise that an individual quote was verified."),
			"limitations": schemaStringArrayDesc("Source-specific restrictions on these reads."),
		},
	}
}
