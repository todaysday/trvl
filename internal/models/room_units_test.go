package models

import (
	"slices"
	"testing"
	"time"
)

func TestRoomPriceComplementsAndOriginalTerms(t *testing.T) {
	room := Room{Price: 200, PriceBasis: PriceBasisRoomTotal, CheckIn: "2028-02-28", CheckOut: "2028-03-01", InventoryOptions: []RoomInventoryQuote{
		{Provider: "seller A", NightlyPrice: 75, PriceBasis: PriceBasisRoomNightly},
		{Provider: "seller B", TotalPrice: 170, PriceBasis: PriceBasisRoomTotal},
		{Provider: "seller C", LeadInPrice: 80, PriceBasis: PriceBasisLeadIn},
		{Provider: "seller D", NightlyPrice: 65, TotalPrice: 145, PriceBasis: PriceBasisTaxInclusiveTotal},
	}}
	room.CompletePriceUnits("2028-02-26", "2028-03-01")
	room.CompletePriceUnits("2028-02-26", "2028-03-01")
	if room.Price != 200 || room.TotalPrice != 200 || room.NightlyPrice != 100 || room.PriceDerived != "nightly_price" {
		t.Fatalf("room: %+v", room)
	}
	q := room.InventoryOptions
	if q[0].TotalPrice != 150 || q[0].PriceDerived != "total_price" || q[1].NightlyPrice != 85 || q[1].PriceDerived != "nightly_price" || q[2].TotalPrice != 0 || q[2].NightlyPrice != 0 || q[3].PriceDerived != "" || q[3].NightlyPrice != 65 || q[3].TotalPrice != 145 {
		t.Fatalf("seller quotes: %+v", q)
	}
	partial := Room{Price: 60, PriceBasis: PriceBasisRoomNightly, CheckIn: "2028-02-28"}
	partial.CompletePriceUnits("2028-02-26", "2028-03-01")
	if partial.TotalPrice != 0 || partial.PriceDerived != "" {
		t.Fatal("borrowed dates from another stay")
	}
}
func TestRoomPriceDerivedTotalIsNotFinal(t *testing.T) {
	yes := true
	base := AccommodationOffer{Currency: "USD", Rooms: 2, OccupancyAdults: 2, NightlyPrice: 50, TotalPrice: 150, PriceBasis: PriceBasisRoomNightly, PriceConfidence: PriceConfidenceRoomLevel, PriceDerived: "total_price", TaxesFeesIncluded: &yes, CheckedAt: time.Now(), PriceScope: "per_room"}
	need := AccommodationNeed{Currency: "USD", Rooms: 2, Adults: 2, MaxTotalPrice: 250}
	result := EvaluateAccommodationOffer(need, base, time.Now())
	if !slices.Contains(result.MissingCriteria, "budget") {
		t.Fatalf("per-room budget ignored: %+v", result)
	}
	base.PriceScope = "entire_party"
	result = EvaluateAccommodationOffer(need, base, time.Now())
	if !result.BookingReadyStatus || result.FinalTripCostReadyStatus || result.FinalTripCostReady() {
		t.Fatalf("estimate promoted, or party multiplied twice: %+v", result)
	}
}
