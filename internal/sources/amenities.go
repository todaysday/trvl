package sources

import (
	"slices"
	"strings"
)

// CanonicalAmenity normalizes spelling, not evidence. Free Wi-Fi is more
// specific than Wi-Fi and a laundry service is not a washing machine.
func CanonicalAmenity(name string) string {
	key := strings.Join(strings.FieldsFunc(strings.ToLower(name), func(r rune) bool {
		return strings.ContainsRune(" \t\r\n_-/‑–", r)
	}), "_")
	switch key {
	case "wi_fi", "wireless_internet":
		return "wifi"
	case "free_wi_fi":
		return "free_wifi"
	case "washing_machine":
		return "washer"
	case "workspace", "work_desk":
		return "dedicated_workspace"
	case "ac", "a_c", "air_conditioned", "air_conditioner", "aircon":
		return "air_conditioning"
	case "hairdryer":
		return "hair_dryer"
	case "fitness", "fitness_center", "fitness_centre":
		return "gym"
	case "swimming_pool":
		return "pool"
	case "pets_allowed":
		return "pet_friendly"
	case "ev_charging_station":
		return "ev_charger"
	case "kitchen_kitchenette":
		return "kitchenette"
	case "family":
		return "family_rooms"
	case "breakfast_included":
		return "free_breakfast"
	default:
		return key
	}
}

// Search keys are independent of amenity IDs returned on a property page.
var amenityCodes = map[string]map[string]string{
	"openbnb": identityCodes("wifi kitchen washer dryer air_conditioning heating dedicated_workspace tv hair_dryer iron pool hot_tub free_parking ev_charger crib king_bed gym bbq_grill breakfast indoor_fireplace self_check_in smoking_allowed smoke_alarm carbon_monoxide_alarm waterfront step_free_access wide_guest_entrance disabled_parking step_free_bedroom wide_bedroom_entrance step_free_bathroom wide_bathroom_entrance ceiling_or_mobile_hoist shower_grab_bar toilet_grab_bar step_free_shower shower_or_bath_chair"),
	"ghotels": {
		"parking": "PARKING", "indoor_pool": "INDOOR_POOL", "outdoor_pool": "OUTDOOR_POOL", "pool": "POOL",
		"gym": "GYM", "restaurant": "RESTAURANT", "breakfast": "BREAKFAST", "spa": "SPA", "beach_access": "BEACH_ACCESS",
		"kid_friendly": "KID_FRIENDLY", "bar": "BAR", "pet_friendly": "PET_FRIENDLY", "room_service": "ROOM_SERVICE",
		"wifi": "WIFI", "air_conditioning": "AIR_CONDITIONED", "all_inclusive": "ALL_INCLUSIVE",
		"wheelchair_accessible": "WHEELCHAIR_ACCESSIBLE", "ev_charger": "EV_CHARGER",
	},
	"pricewin": {
		"pool": "pool", "beach": "beach", "breakfast": "breakfast", "parking": "parking", "gym": "gym", "spa": "spa",
		"airport_shuttle": "airport_shuttle", "kitchen": "kitchen", "family_rooms": "family",
	},
	"hotelscombined": {
		"air_conditioning": "ac", "non_smoking_rooms": "nosmokerooms", "hair_dryer": "hairdryer", "parking": "parking",
		"24hr_front_desk": "24hfrontdesk", "elevator": "elevator", "restaurant": "restaurant",
		"kitchen": "kitchenette", "kitchenette": "kitchenette", "pool": "pool", "towels": "towels",
		"linens": "linens", "increased_accessibility": "facilitiesfordisabledguests", "hot_tub": "hottub",
		"terrace_patio": "terracepatio", "adults_only": "adultsonly", "ev_charger": "evcharger",
		"rooftop": "rooftop", "grill": "grill", "fireplace": "fireplace", "soap_and_shampoo_provided": "soapshampooprovided",
		"wifi": "wifi", "internet": "internet", "airport_shuttle": "shuttle", "spa": "spa", "business_center": "bizcenter",
		"gym": "fitness", "golf": "golf", "game_room": "gameroom", "casino": "casino", "pet_friendly": "pets",
	},
}

func identityCodes(names string) map[string]string {
	codes := map[string]string{}
	for _, key := range strings.Fields(names) {
		codes[key] = key
	}
	return codes
}

var combinedFreebies = map[string]string{
	"free_internet": "freeinternet", "free_parking": "freeparking", "free_cancellation": "freecancellation",
	"free_breakfast": "freebreakfast", "pay_later": "postpay",
	"free_airport_shuttle": "freeairportshuttle", "all_inclusive": "allinclusive",
}

func HotelsCombinedFreebie(name string) string { return combinedFreebies[CanonicalAmenity(name)] }

// AmenityCode returns an empty code for unsupported filters. A broader
// discovery filter must never be used as proof of a room feature.
func AmenityCode(provider, name string) string {
	key := CanonicalAmenity(name)
	if key == "free_wifi" {
		key = "wifi"
	}
	return amenityCodes[provider][key]
}

func AmenityValues(provider string, names []string) []string {
	var codes []string
	for _, name := range names {
		if code := AmenityCode(provider, name); code != "" && !slices.Contains(codes, code) {
			codes = append(codes, code)
		}
	}
	return codes
}

// ListAmenities is backed by the same mappings as provider requests.
func ListAmenities(provider string) []string {
	names := []string{}
	for name := range amenityCodes[provider] {
		names = append(names, name)
	}
	if provider == "hotelscombined" {
		for name := range combinedFreebies {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}
