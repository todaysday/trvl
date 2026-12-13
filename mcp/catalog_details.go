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
	if category == sources.Flights && id == "pricewin" {
		c.Lookup = "fare_recheck"
		c.Data = []string{"seller_fare"}
		c.Limitations = []string{"Requires force_refresh=true and a saved one-way offer with the original segments, seller, cabin and passenger count. Use pricewin_seller to select an original seller. The seller may change prices before checkout."}
		return c
	}
	if category == sources.Ground {
		switch id {
		case "12go":
			c.Lookup = "fare_recheck"
			c.Data = []string{"class_fares", "schedule", "seat_availability", "party_fare"}
			c.Limitations = []string{"Replays the dated query once. If a ferry group ID changes, the same option key, stops, operator, class and times must match uniquely. Older references require the original ID. Unverified units have no party fare. Confirm final charges and exclusive cabin use separately."}
		case "transitous":
			c.Lookup = "trip"
			c.Data = []string{"realtime", "schedule", "stops"}
			c.Limitations = []string{"Original trip reference required; no fare or seat availability check."}
		case "swiss_transport":
			c.Lookup = "trip"
			c.Data = []string{"cancellation", "occupancy_forecast", "realtime", "schedule", "stops"}
			c.Limitations = []string{"Original trip ID and service date required. Occupancy is a forecast, not available seat inventory; no fare check."}
		case "regiojet":
			c.Lookup = "trip"
			c.Data = []string{"class_fares", "fare_conditions", "schedule", "seat_availability", "surcharges"}
			c.Limitations = []string{"Original route ID, departure and arrival station IDs and source currency required. Fares cover one REGULAR adult; mandatory surcharges and credit fares are separate. No final party-total guarantee."}
		}
		return c
	}
	if category != sources.Hotels {
		return c
	}
	c.Lookup = "property"
	switch id {
	case "google_hotels":
		c.Data = []string{"property", "reviews", "seller_rates"}
		c.Limitations = []string{"Google filters and partner rates support one room; a seller minimum may not identify a room category."}
	case "openbnb":
		c.Data = []string{"amenities", "dated_quote", "photos", "property", "reviews"}
		c.Limitations = []string{"Children are sent as a count. Reviews are paginated; use hotel_reviews for further pages."}
	case "pricewin":
		c.Data = []string{"cancellation_policy", "link_comparison", "property", "room_offers", "seller_quotes"}
		c.Limitations = []string{"Seller rechecks require the original stay and seller. Use pricewin_seller with detail_id to select one seller. Room and rate-plan equivalence may remain unverified. Booking and OpenTravel support different lookups. Cancellation terms require a rate_plan_id."}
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
			if hotels.RentalEstimateSupported(id) {
				c.Data = append(c.Data, "dated_rent_estimate")
			}
			if id == "flatio" || id == "anyplace" {
				c.Data = append(c.Data, "reviews")
			}
			switch id {
			case "housinganywhere", "uniplaces", "spotahome", "blueground":
				c.Data = append(c.Data, "availability_calendar")
			}
			c.Limitations = []string{"Inspect checked_stay, availability_checked, room_occupancy_verified and stay_price_verified; a calendar match alone does not establish eligibility or a final total."}
			switch id {
			case "housinganywhere":
				c.Limitations = append(c.Limitations, "Public rental-condition calculations are estimates. Known rent and fees, unknown costs and refundable deposits remain separate; stay_price_verified remains false.")
			case "uniplaces":
				c.Limitations = append(c.Limitations, "Public dated listing pages may expose a payment schedule and tenant fee. Verification requires matching listing, dates, party and reconciled payments; billed lease dates can differ from the requested nights. The standalone pricing API requires authorization.")
			case "wunderflats":
				c.Limitations = append(c.Limitations, "Public fixed-rent calculations are estimates, not confirmed checkout quotes. Seasonal or open-ended amounts and grouped units remain unverified; a group listing does not confirm a specific apartment.")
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
			"lookup":      schemaStringDesc("property for a direct listing lookup, trip for a direct transport lookup, fare_recheck for an exact option in the original query, snapshot_only when only a cached search result can be opened."),
			"data":        schemaStringArrayDesc("Kinds of data the implemented lookup can read when supplied by the source; not a promise that an individual quote was verified."),
			"limitations": schemaStringArrayDesc("Source-specific restrictions on these reads."),
		},
	}
}
