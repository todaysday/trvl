package mcp

import (
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestHostelworldInventoriesRemainSeparateProvisionalCandidates(t *testing.T) {
	rows := []models.HotelResult{
		{Name: "Hostel", HotelID: "hostelworld:123", PropertyType: "hostel", HostelworldInventory: "beds", BookingURL: "https://www.hostelworld.com/hosteldetails.php/example", Currency: "EUR", Price: 20, PriceBasis: models.PriceBasisRoomNightly, Sources: []models.PriceSource{{Provider: "hostelworld", Price: 20, Currency: "EUR", PriceBasis: models.PriceBasisRoomNightly, PriceScope: "per_person"}}},
		{Name: "Hostel", HotelID: "hostelworld:123", PropertyType: "hotel", HostelworldInventory: "rooms", BookingURL: "https://www.hostelworld.com/hosteldetails.php/example", Currency: "EUR", Price: 80, PriceBasis: models.PriceBasisRoomNightly, Sources: []models.PriceSource{{Provider: "hostelworld", Price: 80, Currency: "EUR", PriceBasis: models.PriceBasisRoomNightly, PriceScope: "per_room"}}},
	}
	models.PrepareHotelStayPrices(rows, "2027-06-01", "2027-06-04", 2, nil, 1)
	models.FinalizeHotelPriceTrust(rows, "EUR", time.Now(), nil)
	got := selectAccommodationCandidateHotels(rows, 2, models.AccommodationNeed{CheckIn: "2027-06-01", CheckOut: "2027-06-04", Adults: 2, Rooms: 1})
	if len(got) != 2 {
		t.Fatalf("candidate count = %d, want 2", len(got))
	}
	want := map[string]float64{"beds": 120, "rooms": 240}
	for _, h := range got {
		candidate := accommodationCandidateFromHotel(h)
		if rooms := roomTypesFromHotelSearchInventory(h, models.AccommodationNeed{Adults: 2, Rooms: 1, CheckIn: "2027-06-01", CheckOut: "2027-06-04"}, time.Now()); len(rooms) != 0 {
			t.Errorf("%s produced %d synthetic rooms", h.HostelworldInventory, len(rooms))
		}
		if candidate.HostelworldInventory == "" || candidate.HotelID != "hostelworld:123" || candidate.Name != "Hostel" || candidate.BookingURL == "" {
			t.Errorf("candidate identity/link/inventory lost: %+v", candidate)
		}
		if candidate.TotalPrice != want[h.HostelworldInventory] {
			t.Errorf("%s total = %v, want %v", h.HostelworldInventory, candidate.TotalPrice, want[h.HostelworldInventory])
		}
		if candidate.PriceScope != "entire_party" || len(candidate.Sources) != 1 || candidate.Sources[0].PriceScope != map[string]string{"beds": "per_person", "rooms": "per_room"}[h.HostelworldInventory] {
			t.Errorf("%s price scope lost: candidate=%q source=%+v", h.HostelworldInventory, candidate.PriceScope, candidate.Sources)
		}
		if candidate.OfferCount != 0 || len(h.RoomTypes) != 0 {
			t.Errorf("%s has room verification evidence without room data", h.HostelworldInventory)
		}
	}
	if accommodationHotelIDSupportsRoomLookup(got[0]) || accommodationHotelIDSupportsRoomLookup(got[1]) {
		t.Fatal("Hostelworld ID unexpectedly treated as Google hotel ID")
	}
}
