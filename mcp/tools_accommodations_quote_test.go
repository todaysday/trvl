package mcp

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestAccommodationCandidateQuoteRank(t *testing.T) {
	// Coron: the ID bonus used to move a missing Google quote ahead of both
	// a dated Google estimate and an OpenBNB quote for the requested party.
	need := models.AccommodationNeed{CheckIn: "2027-02-17", CheckOut: "2027-02-23", Adults: 2, Rooms: 1, Currency: "USD"}
	missing := models.HotelResult{Name: "missing", HotelID: "0x1234:0xabcd", BookingURL: "https://www.booking.com/hotel/ph/example.html", Sources: []models.PriceSource{{Provider: "google_hotels", Currency: "USD"}}}
	models.FinalizeHotelResultPriceTrust(&missing, "USD", time.Now(), nil)
	estimate := models.HotelResult{Name: "estimate", HotelID: "ChIJgoogle", Currency: "USD", Price: 44, TotalPrice: 264, NightlyPrice: 44, PriceConfidence: models.PriceConfidenceUnverified, PriceBasis: models.PriceBasisLeadIn}
	opaque := models.HotelResult{Name: "unknown unit", HotelID: "ChIJunknown", Currency: "USD", Price: 25, PriceConfidence: models.PriceConfidenceUnverified, PriceBasis: models.PriceBasisLeadIn}
	room := models.HotelResult{Name: "room", HotelID: "1659961763587666677", Currency: "USD", Price: 92.70, TotalPrice: 92.70, PriceConfidence: models.PriceConfidenceRoomLevel, PriceBasis: models.PriceBasisRoomTotal}
	rows := []models.HotelResult{missing, opaque, estimate, room}
	for _, tc := range []struct {
		order string
		want  []string
	}{
		{"", []string{"room", "estimate", "unknown unit", "missing"}},
		{"rating", []string{"unknown unit", "estimate", "room", "missing"}},
		{"total_price", []string{"unknown unit", "estimate", "room", "missing"}},
	} {
		got := selectAccommodationCandidateHotels(rows, 4, need, tc.order)
		var names []string
		for _, h := range got {
			names = append(names, h.Name)
		}
		if !slices.Equal(names, tc.want) {
			t.Errorf("order %q: got %v, want %v", tc.order, names, tc.want)
		}
	}
	if got := selectAccommodationCandidateHotels(rows, 1, need); len(got) != 1 || got[0].Name != "room" {
		t.Fatalf("first check: %+v", got)
	}
	card := accommodationCandidateFromHotel(missing)
	if card.PriceProvenance != models.PriceUnavailable || !slices.Contains(card.PriceWarnings, models.PriceWarningNoUsableQuote) {
		t.Fatalf("missing evidence: %+v", card)
	}
	data, err := json.Marshal(card)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err = json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	if raw["price_provenance"] != "unavailable" || raw["lead_in_price"] != nil {
		t.Fatalf("unpriced candidate: %s", data)
	}
}

func TestAccommodationCandidateRefill(t *testing.T) {
	for _, tc := range []struct {
		name, availableID             string
		limit, wantChecks, wantOffers int
	}{
		{"first batch succeeds", "ChIJ00", 0, 5, 1},
		{"refill finds sixth", "ChIJ05", 0, 8, 1},
		{"caller cap", "ChIJ05", 5, 5, 0},
		{"ninth out of reach", "ChIJ08", 0, 8, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := budgetHotelFixture(9, 0)
			for i := range rows {
				rows[i].HotelID = "ChIJ0" + string(rune('0'+i))
			}
			calls := stubAccommodationRooms(t, rows)
			record := getRoomAvailabilityWithOptsFunc
			getRoomAvailabilityWithOptsFunc = func(ctx context.Context, opts hotels.RoomSearchOptions) (*hotels.RoomAvailability, error) {
				r, err := record(ctx, opts)
				if opts.HotelID == tc.availableID {
					r.Rooms = []hotels.RoomType{{Name: "Double", Currency: "EUR", Price: 50, NightlyPrice: 50, TotalPrice: 100, MaxGuests: 2, Provider: "Booking.com", ProviderURL: "https://www.booking.com/hotel/ph/example.html", MatchConfidence: models.RoomInventoryMatchExact}}
				}
				return r, err
			}
			args := map[string]any{"location": "Coron", "check_in": futureDateAfter(30), "check_out": futureDateAfter(32), "currency": "EUR", "adults": 2}
			if tc.limit > 0 {
				args["max_candidates"] = tc.limit
			}
			_, v, err := handleSearchAccommodations(t.Context(), args, nil, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			r := v.(accommodationSearchResponse)
			if len(calls) != tc.wantChecks || r.CandidateCount != tc.wantChecks || r.MatchingCount != tc.wantOffers {
				t.Fatalf("checked %d distinct IDs, reported %d, matched %d, want %d checks and %d offers, warnings %v", len(calls), r.CandidateCount, r.MatchingCount, tc.wantChecks, tc.wantOffers, r.Warnings)
			}
		})
	}
}
