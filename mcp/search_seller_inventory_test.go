package mcp

import (
	"reflect"
	"slices"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestCollectSearchSellersHotelInventory(t *testing.T) {
	// Discovery rates, native room details and later verification can each
	// expose a different seller, including a second quote for one room.
	rows := []any{
		[]models.HotelResult{{
			HeadlineProvider: "ghotels",
			Sources: []models.PriceSource{
				{Provider: "ghotels", Seller: "Agoda"},
				{Provider: "HotelsCombined", Seller: "Agoda.com"},
				{Provider: "hotelscombined", Seller: "Booking.com"},
				{Provider: "pricewin", Seller: "booking", RateID: "r1"},
				{Provider: "pricewin", Seller: "Booking.com", RateID: "r2"},
			},
			RoomTypes: []models.Room{{
				Source: "google_hotels", Provider: "Hotels.com",
				InventoryOptions: []models.RoomInventoryQuote{
					{Source: "google_hotels", Provider: "Agoda"},
					{Source: "booking.com", Provider: "Booking.com"},
				},
			}},
		}},
		[]accommodationCandidate{{Sources: []models.PriceSource{{Provider: "pricewin", Seller: "Traveloka"}}}},
		[]hotels.RoomType{{Source: "Google Hotels", Provider: "Direct   Partner"}},
		[]models.AccommodationOffer{{
			Source: "openbnb", Provider: "Airbnb",
			InventoryOptions: []models.RoomInventoryQuote{{Source: "pricewin", Provider: "OpenTravel"}},
		}},
		[]models.RoomInventoryQuote{{Source: "serpapi", Provider: "Expedia"}},
		[]models.PriceSource{{Provider: "google_hotels", Seller: "  direct partner "}},
	}
	want := map[string][]string{
		"booking":        {"Booking.com"}, // The old Google alias shares native sellers.
		"google_hotels":  {"Agoda", "Direct Partner", "Hotels.com"},
		"hotelscombined": {"Agoda.com", "Booking.com"},
		"openbnb":        {"Airbnb"}, "pricewin": {"Booking.com", "OpenTravel", "Traveloka"},
		"serpapi": {"Expedia"},
	}
	for range 2 {
		if got := collectSearchSellers(rows); !reflect.DeepEqual(got, want) {
			t.Fatalf("sellers = %#v, want %#v", got, want)
		}
		slices.Reverse(rows)
	}
}

func TestCollectSearchSellersAllTransportRates(t *testing.T) {
	ground := make([]models.GroundRoute, 25)
	ground[0].Sources = []models.PriceSource{{Provider: "trainline", Seller: "Trainline"}}
	// Sellers in the tail and on a multi-leg fare must survive the display cap.
	ground[24].Sources = []models.PriceSource{{Provider: "ferryhopper", SegmentSources: []models.PriceSource{
		{Provider: "ferryhopper", Seller: "A"}, {Provider: "ferryhopper", Seller: "B"},
	}}}
	got := collectSearchSellers([]any{
		ground,
		[]models.FlightResult{{
			Provider: "google_flights",
			Legs:     []models.FlightLeg{{Airline: "Operating airline"}},
			Sources: []models.PriceSource{
				{Provider: "pricewin", Seller: "Agent A", RateID: "basic"},
				{Provider: "pricewin", Seller: "Agent A", RateID: "flex"},
				{Provider: "pricewin", Seller: "Agent B"},
				{SegmentSources: []models.PriceSource{{Provider: "go2trip", Seller: "Go2Trip"}}},
			},
			SegmentSources: []models.PriceSource{{Provider: "virail", Seller: "Partner"}},
		}},
		[]models.CarOffer{
			{Provider: "Broker", Supplier: "Hertz"},
			{Provider: "Skyscanner", Supplier: "Avis"},
			{Provider: "Avis", Supplier: "Avis"},
		},
	})
	want := map[string][]string{
		"ferryhopper": {"A", "B"}, "trainline": {"Trainline"},
		"pricewin": {"Agent A", "Agent B"}, "go2trip": {"Go2Trip"}, "virail": {"Partner"},
		"skyscanner": {"Avis", "Broker", "Hertz"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("sellers = %#v, want %#v", got, want)
	}
}

func TestCollectSearchSellersNoGuessedPartners(t *testing.T) {
	got := collectSearchSellers([]any{
		nil,
		[]models.PriceSource{
			{Provider: "pricewin", BookingURL: "https://booking.com/deal"},
			{Provider: "pricewin", Seller: "https://agency.test/deal"},
			{Provider: "pricewin", Seller: "//agency.test/offer"},
			{Provider: "pricewin", Seller: "agency.test/offer"},
			{Provider: "pricewin", Seller: "Unknown"},
			{Seller: "No channel"},
		},
		[]models.Room{
			{Source: "google_hotels", Provider: "Google Hotels"},
			{Source: "serpapi", Provider: "Google Hotels"},
			{Source: "ghotels", Provider: "Provider"},
		},
		[]models.AccommodationOffer{{Source: "pricewin", Provider: "pricewin"}},
		[]models.GroundRoute{{Provider: "12go", Legs: []models.GroundLeg{{Provider: "Carrier"}}}},
		[]models.CarOffer{{Provider: "Skyscanner"}},
	})
	if len(got) != 0 {
		t.Fatalf("unexpected inferred labels: %#v", got)
	}
}
