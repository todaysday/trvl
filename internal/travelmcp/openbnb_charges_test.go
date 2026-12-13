package travelmcp

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestOpenBNBFinalQuoteContext(t *testing.T) {
	for _, tc := range []struct {
		name, target, key string
		value             any
	}{
		{"exact", "", "", nil},
		{"approximate", "pricing", "stayTotalIsApproximate", true},
		{"different adults", "guests", "adults", 2.5},
		{"different children", "guests", "children", 0},
		{"invalid pet count", "guests", "pets", "zero"},
		{"different selected nights", "booking", "selectedNights", 3},
		{"different priced nights", "pricing", "nights", 5},
		{"mismatched currency", "pricing", "currencyMatchesRequest", false},
		{"different booking currency", "booking", "currency", "EUR"},
		{"different price currency", "pricing", "currency", "PHP"},
		{"multiple rooms", "request", "rooms", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := hotelRequest()
			req.ChildrenAges = []int{8}
			guests := map[string]any{"adults": 2, "children": 1, "infants": 0, "pets": 0}
			pricing := map[string]any{
				"checkin": req.CheckIn, "checkout": req.CheckOut, "nights": 4,
				"stayTotal": 907.93, "stayTotalSource": "breakdown", "currency": "USD",
				"feesIncluded": true, "feesEvidence": "fee_inclusive_notice", "taxesIncluded": true, "taxesEvidence": "price_label",
			}
			booking := map[string]any{
				"source": "airbnb_dated_quote", "quoteStatus": "checked", "datesVerified": true,
				"requestedCheckin": req.CheckIn, "requestedCheckout": req.CheckOut, "selectedNights": 4,
				"guests": guests, "currency": "USD", "available": true, "pricingStatus": "quoted", "pricing": pricing,
			}
			switch tc.target {
			case "request":
				req.Rooms = tc.value.(int)
			case "guests":
				guests[tc.key] = tc.value
			case "booking":
				booking[tc.key] = tc.value
			case "pricing":
				pricing[tc.key] = tc.value
			}
			env := map[string]any{"listingId": "101", "listing": map[string]any{"booking": booking}}
			h := models.HotelResult{SourceRefs: []models.SourceRef{{Source: "openbnb", ID: "101"}}}
			got, err := enrichOpenBNB(h, env, req)
			if err != nil {
				t.Fatal(err)
			}
			if tc.name != "exact" && tc.name != "approximate" {
				if len(got.RoomTypes) != 0 || len(got.Sources) != 0 || len(got.PriceWarnings) == 0 || len(got.SourceDetails) == 0 {
					t.Fatalf("invalid quote accepted or listing lost: %+v", got)
				}
				return
			}
			if len(got.RoomTypes) != 1 || len(got.Sources) != 1 {
				t.Fatalf("lost dated quote: %+v", got.PriceWarnings)
			}
			room := got.RoomTypes[0]
			if room.TotalPrice != 907.93 || room.TaxesFeesIncluded == nil || !*room.TaxesFeesIncluded ||
				room.ChargeStatus.Approximate != (tc.name == "approximate") || room.ChargeStatus != got.Sources[0].ChargeStatus {
				t.Fatalf("incorrect quote: %+v", room)
			}
		})
	}
}

func TestOpenBNBChargeEvidence(t *testing.T) {
	req := hotelRequest()
	pricing := map[string]any{"checkin": req.CheckIn, "checkout": req.CheckOut, "currency": "USD", "stayTotal": 175,
		"feesIncluded": true, "feesEvidence": "fee_inclusive_notice", "taxesIncluded": nil, "taxesItemized": true,
		"stayTotalSource": "breakdown", "taxes": []any{map[string]any{"amount": 10}}}
	h, ok := mapOpenBNB(map[string]any{"id": "101", "name": "House", "pricing": pricing,
		"availability": map[string]any{"matchType": "exact_dates"}}, req)
	if !ok || len(h.Sources) != 1 {
		t.Fatal("lost search quote")
	}
	src := h.Sources[0]
	if src.TaxesFeesIncluded != nil || src.ChargeStatus.Taxes != "unknown" || src.ChargeStatus.Fees != "included" ||
		src.ChargeStatus.FeesEvidence != "fee_inclusive_notice" || src.TotalPrice != 175 {
		t.Fatalf("inferred from itemization or lost fees: %#v", src)
	}
	booking := map[string]any{"source": "airbnb_dated_quote", "quoteStatus": "checked", "datesVerified": true,
		"requestedCheckin": req.CheckIn, "requestedCheckout": req.CheckOut, "guests": map[string]any{"adults": 2},
		"available": true, "pricingStatus": "quoted", "pricing": pricing}
	env := map[string]any{"listingId": "101", "listing": map[string]any{"booking": booking}}
	pricing["taxesIncluded"], pricing["taxesEvidence"] = true, "price_label"
	got, err := enrichOpenBNB(h, env, req)
	if err != nil || len(got.RoomTypes) != 1 {
		t.Fatalf("no quote: %v", err)
	}
	room := got.RoomTypes[0]
	if room.TaxesFeesIncluded == nil || !*room.TaxesFeesIncluded || room.ChargeStatus.TaxesEvidence != "price_label" ||
		room.ChargeStatus.TotalSource != "breakdown" || room.ChargeStatus != got.Sources[len(got.Sources)-1].ChargeStatus {
		t.Fatalf("missing evidence: %#v", room)
	}
	pricing["taxesEvidence"] = "conflict"
	if s, combined := openBNBCharges(pricing); s.Taxes != "unknown" || combined != nil {
		t.Fatalf("conflict accepted: %#v", s)
	}
	pricing["datesMatchPrice"] = false
	got, err = enrichOpenBNB(h, env, req)
	if err != nil || len(got.RoomTypes) != 0 {
		t.Fatal("accepted conflicting stay dates")
	}
	for _, v := range []any{models.PriceSource{}, models.Room{}, models.AccommodationOffer{}, models.RoomInventoryQuote{}} {
		if raw, err := json.Marshal(v); err != nil || strings.Contains(string(raw), "charge_status") {
			t.Fatalf("wire format changed for unrelated data: %s %v", raw, err)
		}
	}
}
