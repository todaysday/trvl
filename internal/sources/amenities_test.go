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
		"google_hotels":  {"WIFI", "AIR_CONDITIONED", "POOL"},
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
	for _, provider := range []string{"openbnb", "google_hotels", "pricewin", "hotelscombined"} {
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

func TestNativeAmenitiesPreserveSpecificity(t *testing.T) {
	for _, tc := range []struct{ source, name, want string }{
		{"booking", "wifi", "hotelfacility=96"}, {"booking", "free wifi", "hotelfacility=107"},
		{"trivago", "wifi", ""}, {"trivago", "free wifi", "freeWiFi"},
		{"trivago", "breakfast", ""}, {"trivago", "breakfast included", "breakfastIncluded"},
		{"housinganywhere", "washing machine", "amenities:washing_machine"},
		{"blueground", "washing machine", "apartmentAmenities:washerUnit"},
		{"uniplaces", "washing machine", "washing-machine"},
		{"landing", "washing machine", "in_unit_laundry"},
		// Existing providers keep the same broader discovery mapping.
		{"hotelscombined", "free wifi", "wifi"}, {"openbnb", "free wifi", "wifi"},
	} {
		if got := AmenityCode(tc.source, tc.name); got != tc.want {
			t.Errorf("%s %s = %q, want %q", tc.source, tc.name, got, tc.want)
		}
	}
	for _, source := range []string{"booking", "trivago", "housinganywhere", "blueground", "uniplaces", "landing"} {
		for _, name := range ListAmenities(source) {
			if AmenityCode(source, name) == "" {
				t.Errorf("%s advertised unsupported %s", source, name)
			}
		}
	}
}

func TestAnyplaceAmenitiesKeepExactSourceSemantics(t *testing.T) {
	for _, tc := range []struct{ name, want string }{
		{"private_parking", "propertyAmenities:73"}, {"parking", ""},
		{"ensuite_bathroom", "unitAmenities:50"}, {"private_bathroom", ""},
		{"in_unit_laundry", "unitAmenities:88"}, {"washer", ""},
		{"pool", "propertyAmenities:63"}, {"pet_friendly", "rules:12"},
	} {
		if got := AmenityCode("anyplace", tc.name); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.name, got, tc.want)
		}
	}
	for _, name := range ListAmenities("anyplace") {
		if AmenityCode("anyplace", name) == "" {
			t.Errorf("advertised unsupported amenity %s", name)
		}
	}
}
