package sources

import (
	"slices"
	"testing"
)

func TestCanonicalAmenityAliases(t *testing.T) {
	for input, want := range map[string]string{
		"  Wi‑Fi  ": "wifi", "Wireless Internet": "wifi", "Free Wi-Fi": "free_wifi",
		"A/C": "air_conditioning", "Air conditioned": "air_conditioning", "aircon": "air_conditioning",
		"Washing Machine": "washer", "Laundry service": "laundry_service", "work_desk": "dedicated_workspace",
		"Fitness-Centre": "gym", "swimming pool": "pool", "Pets Allowed": "pet_friendly",
		"EV charging station": "ev_charger", "kitchen/kitchenette": "kitchenette",
		"family": "family_rooms", "Breakfast included": "free_breakfast", "breakfast": "breakfast",
	} {
		if got := CanonicalAmenity(input); got != want || CanonicalAmenity(got) != got {
			t.Errorf("CanonicalAmenity(%q) = %q, want %q, stable under normalization", input, got, want)
		}
	}
}

func TestAmenityValuesStayProviderScoped(t *testing.T) {
	request := []string{"free Wi-Fi", "wifi", "A/C", "family", "kitchen", "kitchenette", "work desk", "swimming pool", "pool", "unknown"}
	for provider, want := range map[string][]string{
		"openbnb":        {"wifi", "air_conditioning", "kitchen", "dedicated_workspace", "pool"},
		"ghotels":        {"WIFI", "AIR_CONDITIONED", "POOL"},
		"pricewin":       {"family", "kitchen", "pool"},
		"hotelscombined": {"wifi", "ac", "kitchenette", "pool"},
		"unknown":        nil,
	} {
		if got := AmenityValues(provider, request); !slices.Equal(got, want) {
			t.Errorf("%s sent %q, want %q", provider, got, want)
		}
	}
	if HotelsCombinedFreebie("breakfast included") != "freebreakfast" || HotelsCombinedFreebie("breakfast") != "" || HotelsCombinedFreebie("parking") != "" || AmenityCode("hotelscombined", "free_parking") != "" {
		t.Error("HotelsCombined freebies must use a separate filter group")
	}
}

func TestListAmenitiesMatchesSearchCodes(t *testing.T) {
	for _, provider := range []string{"openbnb", "ghotels", "pricewin", "hotelscombined"} {
		names := ListAmenities(provider)
		if len(names) == 0 || !slices.IsSorted(names) {
			t.Fatalf("%s: missing or unsorted amenities %q", provider, names)
		}
		for i, name := range names {
			if i > 0 && name == names[i-1] {
				t.Errorf("%s: duplicate amenity %s", provider, name)
			}
			if AmenityCode(provider, name) == "" && !(provider == "hotelscombined" && HotelsCombinedFreebie(name) != "") {
				t.Errorf("%s: advertised filter %s has no native code", provider, name)
			}
		}
	}
	if names := ListAmenities("unknown"); len(names) != 0 {
		t.Errorf("unknown provider advertised %q", names)
	}
}
