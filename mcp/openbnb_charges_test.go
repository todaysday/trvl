package mcp

import (
	"slices"
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestOpenBNBChargeStatusToFinalCost(t *testing.T) {
	need := models.AccommodationNeed{CheckIn: "2027-03-14", CheckOut: "2027-03-17", Adults: 2, Rooms: 1, Currency: "USD"}
	for _, tc := range []struct {
		name     string
		status   models.StayChargeStatus
		included *bool
		warning  string
		final    bool
	}{
		{"fees only", models.StayChargeStatus{Taxes: "unknown", Fees: "included", FeesEvidence: "fee_inclusive_notice"}, nil, "tax_status_unknown", false},
		{"tax only", models.StayChargeStatus{Taxes: "included", Fees: "unknown"}, nil, "fee_status_unknown", false},
		{"tax excluded", models.StayChargeStatus{Taxes: "excluded", Fees: "included"}, mcpBoolPtr(false), "taxes_excluded", false},
		{"conflicting", models.StayChargeStatus{Taxes: "unknown", Fees: "included", TaxesEvidence: "conflict"}, nil, "charge_evidence_conflict", false},
		{"approximate", models.StayChargeStatus{Taxes: "included", Fees: "included", Approximate: true}, mcpBoolPtr(true), "approximate_stay_total", false},
		{"exact", models.StayChargeStatus{Taxes: "included", Fees: "included", TotalSource: "breakdown"}, mcpBoolPtr(true), "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := splitRoomFixture("42", "openbnb", need.CheckIn, need.CheckOut, 150)
			h.RoomTypes[0].ChargeStatus = tc.status
			h.RoomTypes[0].TaxesFeesIncluded = tc.included
			now := time.Now()
			rooms := roomTypesFromHotelSearchInventory(h, need, now)
			offers := accommodationOffersFromRooms(h, rooms, need, now)
			if len(offers) != 1 {
				t.Fatalf("offers=%v", offers)
			}
			o := offers[0]
			if !o.BookingReadyStatus || o.FinalTripCostReadyStatus != tc.final || o.TotalPrice != 150 || o.ChargeStatus != tc.status ||
				(tc.warning != "" && !slices.Contains(o.Warnings, tc.warning)) ||
				(tc.status.Taxes == "included" && slices.Contains(o.Warnings, "tax_status_unknown")) {
				t.Fatalf("wrong offer: %#v", o)
			}
			if e := accommodationOfferEvidence(need, h, o, "verified"); e.ChargeStatus != tc.status {
				t.Fatalf("lost charge evidence: %#v", e)
			}
			h = splitBNBFixture("42", need.CheckIn, need.CheckOut, 150)
			q := &h.Sources[0]
			q.Availability, q.PriceConfidence = "available", models.PriceConfidenceRoomLevel
			q.TaxesFeesIncluded, q.ChargeStatus = tc.included, tc.status
			got := splitOpenBNB(h, need, hotels.HotelSearchOptions{}, false)
			if len(got) != 1 || got[0].Confirmed != tc.final {
				t.Fatalf("wrong segment: %#v", got)
			}
		})
	}
}
