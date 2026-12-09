package hotels

import (
	"context"
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestTravelMCPRoomEnrichmentPreservesRemoteAndEveryNativeRate(t *testing.T) {
	origFetch, origRM := fetchRoomAvailability, HotelRateManager
	t.Cleanup(func() { fetchRoomAvailability, HotelRateManager = origFetch, origRM })
	HotelRateManager = NewRateManager()
	yes, no := true, false
	checked := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	rates := []models.RoomInventoryQuote{
		{Provider: "Booking.com", Source: "booking.com", RateID: "flex", ProviderRoomName: "Double", NightlyPrice: 90, TotalPrice: 180,
			Currency: "EUR", Refundable: &yes, TaxesFeesIncluded: &yes, Board: "breakfast", CancellationPolicy: "until arrival",
			OccupancyAdults: 2, Rooms: 1, CheckedAt: checked, Warnings: []string{"provider-note"}},
		{Provider: "Expedia", Source: "google_hotels", RateID: "fixed", ProviderRoomName: "Double", NightlyPrice: 80, TotalPrice: 160,
			Currency: "EUR", Refundable: &no, Board: "room_only"},
	}
	fetchRoomAvailability = func(context.Context, RoomSearchOptions) (*RoomAvailability, error) {
		return &RoomAvailability{Success: true, CheckIn: "2027-01-10", CheckOut: "2027-01-12", Rooms: []RoomType{{
			Name: "Double", Price: 100, Currency: "EUR", Source: "google_hotels", RateID: "native", InventoryOptions: rates,
		}}}, nil
	}
	remote := models.Room{Name: "Apartment", Source: "openbnb", RateID: "remote", Price: 200, Currency: "EUR"}
	h := models.HotelResult{HotelID: "/g/123", RoomTypes: []models.Room{remote}, Sources: []models.PriceSource{{Provider: "openbnb", RateID: "remote", Price: 200, Currency: "EUR"}}}
	got := enrichHotelRooms(context.Background(), []models.HotelResult{h}, HotelSearchOptions{CheckIn: "2027-01-10", CheckOut: "2027-01-12", Currency: "EUR", Guests: 2, Rooms: 1})[0]
	if len(got.RoomTypes) != 2 || got.RoomTypes[0].RateID != "remote" || len(got.RoomTypes[1].InventoryOptions) != 2 {
		t.Fatalf("remote room or native inventory disappeared: %+v", got.RoomTypes)
	}
	if len(got.Sources) != 4 {
		t.Fatalf("only the winning native rate survived: %+v", got.Sources)
	}
	for _, source := range got.Sources {
		if source.RateID == "flex" && (source.Board != "breakfast" || source.Refundable == nil || !*source.Refundable ||
			source.PriceBasis != models.PriceBasisRoomNightly || source.CheckIn != "2027-01-10" || source.Adults == nil || *source.Adults != 2 || !source.RetrievedAt.Equal(checked)) {
			t.Errorf("native rate lost conditions/units/stay: %+v", source)
		}
	}
	*got.RoomTypes[1].InventoryOptions[0].Refundable = false
	if !*rates[0].Refundable {
		t.Error("enriched inventory shares provider pointers")
	}
}
