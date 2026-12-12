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
	"openbnb": identityCodes(openBNBAmenities),
	"booking": {
		"parking": "hotelfacility=2", "restaurant": "hotelfacility=3", "room_service": "hotelfacility=5",
		"bar": "hotelfacility=7", "24hr_front_desk": "hotelfacility=8", "sauna": "hotelfacility=10",
		"gym": "hotelfacility=11", "garden": "hotelfacility=14", "terrace": "hotelfacility=15",
		"non_smoking_rooms": "hotelfacility=16", "airport_shuttle": "hotelfacility=17",
		"business_center": "hotelfacility=20", "laundry_service": "hotelfacility=22",
		"increased_accessibility": "hotelfacility=25", "family_rooms": "hotelfacility=28",
		"elevator": "hotelfacility=48", "spa": "hotelfacility=54", "wifi": "hotelfacility=96",
		"free_wifi": "hotelfacility=107", "air_conditioning": "hotelfacility=109", "pool": "hotelfacility=433",
	},
	"trivago": {
		"air_conditioning": "airConditioning", "free_breakfast": "breakfastIncluded",
		"free_cancellation": "freeCancellation", "free_wifi": "freeWiFi", "gym": "gym",
		"kitchen": "kitchen", "parking": "parking", "pet_friendly": "petFriendly", "pool": "pool", "spa": "spa",
	},
	"agoda": {
		"pool": "HotelFacilities:93", "internet": "HotelFacilities:90", "parking": "HotelFacilities:80",
		"airport_shuttle": "HotelFacilities:17", "gym": "HotelFacilities:92", "24hr_front_desk": "HotelFacilities:116",
		"kid_friendly": "HotelFacilities:89", "non_smoking_rooms": "HotelFacilities:15", "restaurant": "HotelFacilities:11",
		"pet_friendly": "HotelFacilities:24", "increased_accessibility": "HotelFacilities:16", "business_center": "HotelFacilities:88",
		"heating": "RoomAmenities:143", "tv": "RoomAmenities:35", "coffee_maker": "RoomAmenities:47",
		"refrigerator": "RoomAmenities:86", "kitchen": "RoomAmenities:42", "balcony": "RoomAmenities:43",
		"washer": "RoomAmenities:87", "bathtub": "RoomAmenities:37", "ironing_facilities": "RoomAmenities:33",
		"air_conditioning": "RoomAmenities:25", "private_pool": "RoomAmenities:50",
		"free_breakfast": "RoomBenefits:78322", "free_cancellation": "PaymentOptions:49499",
	},
	// Namespaced values keep the source's distinct filter families intact.
	// These are the public search controls, not property-level evidence.
	"housinganywhere": {
		"washer": "amenities:washing_machine", "dishwasher": "amenities:dishwasher",
		"air_conditioning": "amenities:ac", "dryer": "amenities:dryer",
		"dedicated_workspace": "amenities:desk", "tv": "amenities:tv", "heating": "amenities:heating",
		"kitchen": "facilities:kitchen", "private_bathroom": "facilities:private_bathroom",
		"parking": "facilities:parking", "balcony": "facilities:balcony_terrace",
		"pet_friendly": "facilities:pets_friendly", "wheelchair_accessible": "facilities:wheelchair_accessible",
		"garden": "facilities:garden",
	},
	"blueground": {
		"washer": "apartmentAmenities:washerUnit", "dishwasher": "apartmentAmenities:dishwasher",
		"air_conditioning": "apartmentAmenities:airConditioning", "balcony": "apartmentAmenities:balcony",
		"fireplace": "apartmentAmenities:fireplace", "pool": "buildingAmenities:pool",
		"parking": "buildingAmenities:parkingSpace", "pet_friendly": "buildingAmenities:petsAllowed",
		"elevator": "buildingAmenities:elevatorInTheBuilding", "garden": "buildingAmenities:garden",
	},
	"uniplaces": {
		"wifi": "wi-fi", "washer": "washing-machine", "dishwasher": "dishwasher",
		"air_conditioning": "air-conditioning", "elevator": "elevator", "oven": "oven",
		"microwave": "microwave", "tv": "cable-tv", "heating": "central-heating",
		"pet_friendly": "pets-allowed",
	},
	"landing": {
		"pet_friendly": "pets", "parking": "parking", "pool": "pool", "gym": "gym",
		"washer": "in_unit_laundry", "air_conditioning": "air_conditioned",
		"balcony": "balcony", "elevator": "elevator", "self_check_in": "self_check_in",
	},
	"anyplace": {
		"balcony": "unitAmenities:69", "bathtub": "unitAmenities:46", "microwave": "unitAmenities:21",
		"dishwasher": "unitAmenities:30", "in_unit_laundry": "unitAmenities:88",
		"ensuite_bathroom": "unitAmenities:50", "air_conditioning": "unitAmenities:62",
		"private_parking": "propertyAmenities:73", "laundry_on_site": "propertyAmenities:4",
		"resident_lounge": "propertyAmenities:8", "gym": "propertyAmenities:2", "pool": "propertyAmenities:63",
		"coworking_space": "propertyAmenities:28", "pet_friendly": "rules:12",
	},
	"google_hotels": {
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

func identityCodes(filters map[string]AmenityFilter) map[string]string {
	codes := make(map[string]string, len(filters))
	for key := range filters {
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
	if code := amenityCodes[provider][key]; code != "" {
		return code
	}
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
