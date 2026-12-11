package hotels

import (
	"slices"
	"testing"
)

func TestOpenBNBBridgeFilters(t *testing.T) {
	o := HotelSearchOptions{
		PlaceID: "x", NELat: new(3.0), NELng: new(4.0), SWLat: new(0.0), SWLng: new(-1.0),
		HostLanguages: []string{"en", "fil"}, MinReviewCount: 14, GuestFavorite: true, Luxe: true, PrivateBathroom: true,
		Guests: 3, ChildrenAges: []int{8}, Infants: 1, Pets: 2,
		MaxTotalPrice: new(0.0), DiscoverPartialStays: true, MinPartialNights: 4, MaxPartialSearches: 7, DateFlexibilityDays: 3,
		Sort: "nights_covered", SortOrder: "asc", TargetResults: 30, MaxPages: 4,
	}
	r := bridgeHotelRequest("Suva", o)
	if r.PlaceID != "x" || *r.NELat != 3 || *r.NELng != 4 || *r.SWLat != 0 || *r.SWLng != -1 ||
		!slices.Equal(r.HostLanguages, o.HostLanguages) || !r.GuestFavorite || !r.Luxe || !r.PrivateBathroom || r.MinReviewCount != 14 ||
		r.Adults != 2 || len(r.ChildrenAges) != 1 || r.Infants != 1 || r.Pets != 2 ||
		r.MaxTotalPrice == nil || *r.MaxTotalPrice != 0 || !r.DiscoverPartialStays || r.MinPartialNights != 4 || r.MaxPartialSearches != 7 || r.DateFlexibilityDays != 3 ||
		r.Sort != "nights_covered" || r.SortOrder != "asc" || r.TargetResults != 30 || r.MaxPages != 4 {
		t.Fatalf("lost OpenBNB options: %+v", r)
	}
	r = bridgeHotelRequest("Suva", HotelSearchOptions{Cursor: "c2"})
	if r.Cursor != "c2" || r.MaxTotalPrice != nil || r.NELat != nil || r.DiscoverPartialStays {
		t.Fatalf("incorrect continuation settings: %+v", r)
	}
}

func TestHotelSearchKeyOpenBNB(t *testing.T) {
	opts := []HotelSearchOptions{
		{}, {PlaceID: "x"}, {HostLanguages: []string{"en"}}, {MinReviewCount: 4}, {MaxTotalPrice: new(0.0)},
		{DiscoverPartialStays: true}, {DateFlexibilityDays: 1}, {GuestFavorite: true}, {Luxe: true},
		{PrivateBathroom: true}, {Pets: 1}, {Infants: 1}, {TargetResults: 2}, {Cursor: "a"}, {Cursor: "b"},
		{MaxPages: 3}, {MaxPages: 4}, {MaxPages: 5}, {Sort: "rating", SortOrder: "asc"}, {Sort: "rating", SortOrder: "desc"},
		{NELat: new(1.0), SWLat: new(0.0), SWLng: new(-1.0), NELng: new(0.0)},
	}
	keys := map[string]int{}
	for i, o := range opts {
		o.Sources = []string{"openbnb"}
		key := hotelSearchKey("Suva", o)
		if prev, ok := keys[key]; ok {
			t.Errorf("search keys collide for cases %d and %d", prev, i)
		}
		keys[key] = i
	}
}

func TestHotelSearchKeyProviderPageLimits(t *testing.T) {
	for _, source := range []string{"housinganywhere", "pricewin", "openbnb", "landing", "flatio", "blueground", "spotahome"} {
		opts := HotelSearchOptions{
			Sources: []string{source}, CheckIn: "2031-03-01", CheckOut: "2031-04-01", StayTerm: StayAuto,
		}
		initial := hotelSearchKey("Vienna", opts)
		opts.MaxPages = 3
		if hotelSearchKey("Vienna", opts) == initial {
			t.Errorf("%s default pagination differs from three pages", source)
		}
	}
}
