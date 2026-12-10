package models

import (
	"testing"
	"time"
)

func TestHotelVariantsWeakNamesAndStableIDs(t *testing.T) {
	a := HotelResult{Name: "Grand", SourceRefs: []SourceRef{{Source: "hotelscombined", Namespace: "search_name", ID: "Grand"}}}
	b := a.Clone()
	if got := MergeHotelResults([]HotelResult{a, b}); len(got) != 2 {
		t.Fatalf("display name merged two properties: %+v", got)
	}
	a.SourceRefs = append(a.SourceRefs, SourceRef{Source: "hotelscombined", Namespace: "hotelscombined_hotel", ID: "101"})
	b = a.Clone()
	b.SourceRefs[0].ID = "Grand Hotel"
	if got := MergeHotelResults([]HotelResult{a, b}); len(got) != 1 {
		t.Fatal("an alternate display name vetoed a stable property ID")
	}
}

func TestHotelVariantsCombineRatesWithoutLosingConditions(t *testing.T) {
	base := RoomInventoryQuote{Provider: "Agoda", Source: "pricewin", RateID: "R", ProviderURL: "https://example.com/A", Currency: "USD", TotalPrice: 110, Rooms: 1, OccupancyAdults: 2, OccupancyChildren: []int{4, 7}, CheckedAt: time.Unix(100, 0)}
	quote := base
	quote.CheckedAt = time.Unix(120, 0)
	quote.OccupancyChildren = []int{7, 4}
	all := []RoomInventoryQuote{quote}
	yes := true
	for _, change := range []func(*RoomInventoryQuote){
		func(q *RoomInventoryQuote) { q.Provider = "Booking.com" },
		func(q *RoomInventoryQuote) { q.Source = "agoda" },
		func(q *RoomInventoryQuote) { q.RateID = "r" },
		func(q *RoomInventoryQuote) { q.ProviderURL = "https://example.com/a" },
		func(q *RoomInventoryQuote) { q.TaxesFeesIncluded = &yes },
		func(q *RoomInventoryQuote) { q.Board = "Breakfast" },
		func(q *RoomInventoryQuote) { q.Refundable = &yes },
		func(q *RoomInventoryQuote) { q.Rooms = 2 },
		func(q *RoomInventoryQuote) { q.OccupancyChildren = []int{7, 5} },
		func(q *RoomInventoryQuote) { q.Currency = "EUR" },
	} {
		q := base
		change(&q)
		all = append(all, q)
	}
	r := Room{Name: "Double", Provider: "Agoda", Source: "pricewin", InventoryOptions: []RoomInventoryQuote{base}}
	s := r
	s.InventoryOptions = all
	got := MergeHotelRooms([]Room{r, s}, []Room{s, r})
	if len(got) != 1 || len(got[0].InventoryOptions) != len(all) || !got[0].InventoryOptions[0].CheckedAt.Equal(quote.CheckedAt) {
		t.Fatalf("wanted one room with %d distinct rates and current timestamp, got %+v", len(all), got)
	}
	got[0].InventoryOptions[0].OccupancyChildren[0] = 12
	if quote.OccupancyChildren[0] != 7 {
		t.Fatal("merged option aliased the input")
	}
}

func TestHotelVariantsRepeatedSearchAndEnrichment(t *testing.T) {
	a := HotelResult{Name: "Grand", Price: 110, Currency: "usd", SourceRefs: []SourceRef{{Source: "pricewin", Namespace: "booking", ID: "H1"}},
		Sources:   []PriceSource{{Provider: "pricewin", Seller: "Agoda", Price: 110, Currency: "usd", BookingURL: "https://example.com/A"}},
		RoomTypes: []Room{{Name: "Double", Provider: "Agoda", Price: 110}},
	}
	b := a.Clone()
	b.Sources = append(b.Sources, PriceSource{Provider: "pricewin", Seller: "Booking.com", Price: 110, Currency: "USD", BookingURL: "https://example.com/B"})
	c := a.Clone()
	c.Sources[0].Provider = "agoda"
	got := MergeHotelResults(MergeHotelResults([]HotelResult{a, b}), []HotelResult{a, b, c})
	if len(got) != 1 || len(got[0].Sources) != 3 || len(got[0].RoomTypes) != 2 {
		t.Fatalf("wanted direct and two aggregator offers, preserving both acquisition channels: %+v", got)
	}
}
