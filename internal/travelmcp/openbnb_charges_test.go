package travelmcp

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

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
