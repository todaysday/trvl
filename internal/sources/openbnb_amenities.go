package sources

import "maps"

// AmenityFilter describes a requestable filter, independent of evidence
// about a particular room or listing.
type AmenityFilter struct {
	Label       string `json:"label"`
	Description string `json:"description"`
}

// OpenBNBAmenities returns the same names used to construct provider requests.
func OpenBNBAmenities() map[string]AmenityFilter {
	return maps.Clone(openBNBAmenities)
}

// Filter names and meanings follow OpenBNB integrate/community, amenities.ts.
// Search codes are the names themselves, including the waterfront category.
var openBNBAmenities = map[string]AmenityFilter{
	"wifi":                    {"Wi-Fi", "Check speed and signal coverage for the rooms you plan to use."},
	"kitchen":                 {"Kitchen", "Confirm appliances and whether other guests share the kitchen."},
	"washer":                  {"Washer", "Check where the washing machine is, who shares it and whether it costs extra."},
	"dryer":                   {"Dryer", "Check the clothes dryer's location, any fees and shared access."},
	"air_conditioning":        {"Air conditioning", "Confirm which rooms have cooling."},
	"heating":                 {"Heating", "Check the heating system and which rooms it serves."},
	"dedicated_workspace":     {"Dedicated workspace", "Check the desk, chair and privacy in the work area."},
	"tv":                      {"TV", "Confirm the channels or streaming services you need."},
	"hair_dryer":              {"Hair dryer", "The host lists a hair dryer for guests."},
	"iron":                    {"Iron", "The host lists an iron for pressing clothes."},
	"pool":                    {"Pool", "Check opening dates, hours, heating and whether the pool is shared."},
	"hot_tub":                 {"Hot tub", "Check opening hours and whether access is private."},
	"free_parking":            {"Free parking", "Check where to park, space availability and vehicle size limits."},
	"ev_charger":              {"EV charger", "Confirm the plug type, charging rate, fees and guest access."},
	"crib":                    {"Crib", "Confirm the crib type and whether you must request it in advance."},
	"king_bed":                {"King bed", "Check which bedroom has the king bed."},
	"gym":                     {"Gym", "Check gym equipment, access times and any extra fees."},
	"bbq_grill":               {"BBQ grill", "Check fuel, sharing arrangements and grilling rules."},
	"breakfast":               {"Breakfast", "Confirm what breakfast includes and when the host serves it."},
	"indoor_fireplace":        {"Indoor fireplace", "Check the type, available fuel and house rules."},
	"self_check_in":           {"Self check-in", "Check arrival hours and how the host provides access."},
	"smoking_allowed":         {"Smoking allowed", "Read the house rules for permitted areas and restrictions."},
	"smoke_alarm":             {"Smoke alarm", "The host reports a smoke alarm. Its condition is unverified."},
	"carbon_monoxide_alarm":   {"Carbon monoxide alarm", "The host reports a carbon monoxide alarm. Its condition is unverified."},
	"waterfront":              {"Waterfront", "This is a search category. Check the water body, distance and access."},
	"step_free_access":        {"Step-free guest access", "Check photos of the entire path to the entrance for steps."},
	"wide_guest_entrance":     {"Wide guest entrance", "The host reports an entrance over 32 in (81 cm) wide. Confirm the measurements."},
	"disabled_parking":        {"Accessible parking", "Check space width and the route between parking and the entrance."},
	"step_free_bedroom":       {"Step-free bedroom access", "Check which bedroom has a route without steps from the entrance."},
	"wide_bedroom_entrance":   {"Wide bedroom entrance", "Confirm which bedroom has a doorway over 32 in (81 cm) wide."},
	"step_free_bathroom":      {"Step-free bathroom access", "Confirm the full route to the accessible bathroom."},
	"wide_bathroom_entrance":  {"Wide bathroom entrance", "Confirm which bathroom has a doorway over 32 in (81 cm) wide."},
	"ceiling_or_mobile_hoist": {"Ceiling or mobile hoist", "Ask the host about availability, placement and compatibility."},
	"shower_grab_bar":         {"Shower grab bar", "Use accessibility photos to check the position of the shower bar."},
	"toilet_grab_bar":         {"Toilet grab bar", "Check photos for the location of the support bar beside the toilet."},
	"step_free_shower":        {"Step-free shower", "Check photos for entry width, floor level and any threshold."},
	"shower_or_bath_chair":    {"Shower or bath chair", "Confirm the seat type, size and availability with the host."},
}
