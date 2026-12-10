package mcp

import (
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestRoomVariantsChooseMatchingRatePreserveEverySeller(t *testing.T) {
	now := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	yes, no := true, false
	need := models.AccommodationNeed{Adults: 2, ChildrenAges: []int{5, 7}, Rooms: 1, Currency: "EUR", FreeCancellationRequired: true}
	primary := models.RoomInventoryQuote{
		Provider: "Agoda", Source: "pricewin", ProviderRoomName: "Suite", RateID: "R",
		ProviderURL: "https://example.org/agoda/R", Currency: "EUR", TotalPrice: 220,
		FreeCancellation: &no, Refundable: &no, Board: "Room only", OccupancyAdults: 2,
		OccupancyChildren: []int{5, 7}, Rooms: 1, MatchConfidence: models.RoomInventoryMatchExact,
		PriceBasis: models.PriceBasisRoomTotal, PriceConfidence: models.PriceConfidenceRoomLevel,
		CheckedAt: now,
	}
	direct := primary
	direct.Source = "agoda"
	direct.ProviderURL = "https://example.org/direct/R"
	flex := primary
	flex.RateID = "F"
	flex.Provider = "Booking.com"
	flex.ProviderURL = "https://example.org/booking/F"
	flex.Board = "Breakfast"
	flex.FreeCancellation, flex.Refundable, flex.BreakfastIncluded = &yes, &yes, &yes
	flex.OccupancyChildren = []int{7, 5}
	otherAge := flex
	otherAge.TotalPrice = 125
	otherAge.OccupancyChildren = []int{7, 6}
	otherParty := flex
	otherParty.TotalPrice = 115
	otherParty.OccupancyAdults = 3
	otherUnits := flex
	otherUnits.TotalPrice = 120
	otherUnits.Rooms = 2
	hotel := models.HotelResult{Name: "One", HotelID: "hotel1", RoomTypes: []models.Room{{
		Name: "Suite", MaxGuests: 5, Source: primary.Source, Provider: primary.Provider, ProviderURL: primary.ProviderURL, RateID: primary.RateID,
		TotalPrice: primary.TotalPrice, Currency: "EUR", Refundable: &no, Board: primary.Board,
		InventoryOptions: []models.RoomInventoryQuote{primary, direct, otherAge, otherParty, otherUnits, flex, flex},
	}}}
	rooms := roomTypesFromHotelSearchInventory(hotel, need, now)
	offers := accommodationOffersFromRooms(hotel, rooms, need, now)
	if len(offers) != 1 {
		t.Fatalf("expected one room, got %+v", offers)
	}
	o := offers[0]
	if len(o.InventoryOptions) != 6 || o.Provider != "Booking.com" || o.Source != "pricewin" || o.RateID != "F" || o.ProviderURL != flex.ProviderURL || o.TotalPrice != 220 || !o.CriteriaMatched || !o.OccupancyMatched || !o.BookingReadyStatus {
		t.Fatalf("wrong rate or lost variants: %+v", o)
	}
	if v := verifiedRateFromOffers(offers); v == nil || v.Provider != o.Provider || v.Source != o.Source || v.RateID != o.RateID || v.BookingURL != o.ProviderURL || v.Price != o.TotalPrice {
		t.Fatalf("verified rate disagrees with matching offer: %+v", v)
	}
	if inventoryCompleteness([]models.RoomInventoryQuote{{Provider: "Booking"}, {Provider: "booking.com"}}) != models.RoomInventoryCompletenessSingleProvider {
		t.Fatal("seller aliases were counted independently")
	}
}

func TestRoomVariantsKeepPropertyUnitsAndLinks(t *testing.T) {
	now := time.Now()
	need := models.AccommodationNeed{Adults: 2, Rooms: 1, CheckIn: "2027-03-10", CheckOut: "2027-03-14", Currency: "USD"}
	h := models.HotelResult{Sources: []models.PriceSource{
		{Provider: "agoda", Seller: "Agoda", Price: 51, Currency: "USD", PriceBasis: models.PriceBasisRoomNightly},
		{Provider: "pricewin", Seller: "Agoda", Price: 204, Currency: "USD", PriceBasis: models.PriceBasisRoomTotal, BookingURL: "https://example.org/offer/1"},
		{Provider: "hotelscombined", Seller: "Booking", Price: 65, Currency: "USD", PriceBasis: models.PriceBasisLeadIn, BookingURL: "https://example.org/offer/2"},
		{Provider: "pricewin", Price: 10, Currency: "USD", CheckIn: "2027-03-09"},
		{Provider: "flatio", Price: 200, Currency: "USD", PriceBasis: models.PriceBasisMonthly},
	}}
	rooms := propertyLevelRoomsFromHotelSources(h, need, now)
	if len(rooms) != 3 {
		t.Fatalf("wrong property variant count: %+v", rooms)
	}
	if rooms[0].NightlyPrice != 51 || rooms[0].TotalPrice != 204 || rooms[0].PriceDerived != "total_price" || rooms[1].TotalPrice != 204 || rooms[1].NightlyPrice != 51 || rooms[1].PriceDerived != "nightly_price" || rooms[1].Provider != "Agoda" || rooms[1].Source != "pricewin" || rooms[1].ProviderURL != h.Sources[1].BookingURL {
		t.Fatalf("price amount attached to wrong unit or seller: %+v", rooms)
	}
	if rooms[2].TotalPrice != 0 || rooms[2].NightlyPrice != 0 || rooms[2].InventoryOptions[0].LeadInPrice != 65 {
		t.Fatalf("unknown unit became a stay total or vanished: %+v", rooms[2])
	}
	offers := accommodationOffersFromRooms(h, rooms, need, now)
	if len(offers) != 1 || offers[0].BookingReadyStatus || len(offers[0].InventoryOptions) != 3 || verifiedRateFromOffers(offers) != nil {
		t.Fatalf("property evidence promoted to verified inventory: %+v", offers)
	}
	unknown := accommodationOffersFromRooms(h, rooms[2:], need, now)[0]
	if unknown.LeadInPrice != 65 || unknown.TotalPrice != 0 || unknown.NightlyPrice != 0 || unknown.Provider != "Booking.com" {
		t.Fatalf("fabricated lead-in unit: %+v", unknown)
	}
}

func TestRoomVariantsSeparateHiddenChannelsAndKeepNestedRates(t *testing.T) {
	a := hotels.RoomType{Name: "Suite", Provider: "Agoda", Source: "agoda", Price: 100, Currency: "EUR"}
	b := a
	b.Source = "pricewin"
	got := mergeDetailAndSearchInventoryRooms([]hotels.RoomType{a}, []hotels.RoomType{a, b})
	if len(got) != 2 {
		t.Fatalf("channel lost in room dedup: %+v", got)
	}
	q := models.RoomInventoryQuote{Source: "pricewin", Provider: "Agoda", ProviderRoomName: "Suite", RateID: "R", TotalPrice: 100, Currency: "EUR", PriceBasis: models.PriceBasisRoomTotal, PriceConfidence: models.PriceConfidenceRoomLevel}
	h := models.HotelResult{RoomTypes: []models.Room{{Name: "Suite", InventoryOptions: []models.RoomInventoryQuote{q}}}}
	need := models.AccommodationNeed{Adults: 2}
	now := time.Now()
	offers := accommodationOffersFromRooms(h, roomTypesFromHotelSearchInventory(h, need, now), need, now)
	if len(offers) != 1 || offers[0].RateID != "R" || offers[0].Source != "pricewin" || offers[0].TotalPrice != 100 {
		t.Fatalf("unpriced room lost its priced rate: %+v", offers)
	}
}

func TestRoomVariantsNoForeignCurrencyNumericComparison(t *testing.T) {
	orig := convertRateFunc
	defer func() { convertRateFunc = orig }()
	convertRateFunc = func(string, string) (float64, bool) { return 0, false }
	rooms := []hotels.RoomType{
		{Name: "Double", Provider: "A", Source: "pricewin", Currency: "JPY", TotalPrice: 15000},
		{Name: "Double", Provider: "B", Source: "agoda", Currency: "EUR", TotalPrice: 50},
	}
	offers := accommodationOffersFromRooms(models.HotelResult{}, rooms, models.AccommodationNeed{}, time.Now())
	if len(offers) != 1 || offers[0].Provider != "A" || len(offers[0].InventoryOptions) != 2 {
		t.Fatalf("compared different currencies: %+v", offers)
	}
}

func TestRoomVariantsKeepNightlyBasisAcrossProjections(t *testing.T) {
	yes := true
	now := time.Now()
	need := models.AccommodationNeed{CheckIn: "2027-07-23", CheckOut: "2027-07-26", Rooms: 1, Adults: 2, Currency: "USD"}
	room := models.Room{Name: "Double", Source: "example", Provider: "A", Currency: "USD", Price: 80, PriceBasis: models.PriceBasisRoomNightly, PriceConfidence: models.PriceConfidenceRoomLevel, PriceScope: "per_room", TaxesFeesIncluded: &yes, MaxGuests: 2}
	h := models.HotelResult{Name: "Example"}
	converted, ok := roomTypeFromSearchRoom(h, room, need, now)
	if !ok || converted.Price != 80 || converted.TotalPrice != 240 || converted.NightlyPrice != 80 || converted.PriceDerived != "total_price" || converted.PriceScope != "per_room" {
		t.Fatalf("room: %+v", converted)
	}
	results := accommodationOffersFromRooms(h, []hotels.RoomType{converted}, need, now)
	if len(results) != 1 {
		t.Fatalf("offers: %+v", results)
	}
	got := results[0]
	if got.PriceBasis != models.PriceBasisRoomNightly || got.PriceConfidence != models.PriceConfidenceRoomLevel || got.TotalPrice != 240 || got.PriceDerived != "total_price" || got.FinalTripCostReadyStatus || got.InventoryOptions[0].PriceDerived != "total_price" {
		t.Fatalf("offer: %+v", got)
	}
	rate := verifiedRateFromOffers(results)
	if rate == nil || rate.Price != 80 || rate.PriceDerived != "total_price" || rate.TotalPrice != 240 || rate.PriceScope != "per_room" {
		t.Fatalf("rate: %+v", rate)
	}
}
