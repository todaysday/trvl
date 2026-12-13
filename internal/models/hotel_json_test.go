package models

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestHotelPriceJSONMissingAndRecovered(t *testing.T) {
	h := HotelResult{Name: "Test", Price: 100, PriceBasis: PriceBasisLeadIn, RetrievedAt: trustNow,
		Sources: []PriceSource{{Provider: "google_hotels", Currency: "USD", PriceConfidence: PriceConfidenceVerified, Freshness: FreshnessLive, BookingURL: "https://example.com/stay"}}}
	FinalizeHotelResultPriceTrust(&h, "USD", trustNow, nil)
	check := func(want any) {
		t.Helper()
		raw, err := json.Marshal(h)
		if err != nil {
			t.Fatal(err)
		}
		var row map[string]any
		if err := json.Unmarshal(raw, &row); err != nil {
			t.Fatal(err)
		}
		s := row["sources"].([]any)[0].(map[string]any)
		if _, ok := row["price"]; !ok || row["price"] != want || s["booking_url"] == nil {
			t.Fatalf("bad headline: %s", raw)
		}
		if _, ok := s["price"]; !ok || s["price"] != nil || s["price_provenance"] != "unavailable" || s["freshness"] != nil || s["price_confidence"] != nil {
			t.Fatalf("invented source quote: %s", raw)
		}
		if want == nil && (row["price_provenance"] != "unavailable" || row["retrieved_at"] != nil || row["price_basis"] != nil) {
			t.Fatalf("stale price fields: %s", raw)
		}
		if want != nil && (row["price_provenance"] == "unavailable" || slices.Contains(h.PriceWarnings, PriceWarningNoUsableQuote)) {
			t.Fatalf("stale warning: %s", raw)
		}
		var roundTrip HotelResult
		if err := json.Unmarshal(raw, &roundTrip); err != nil || roundTrip.Price != h.Price || len(roundTrip.Sources) != len(h.Sources) {
			t.Fatalf("round trip: %v %s", err, raw)
		}
	}
	check(nil)
	h.Sources = append(h.Sources, PriceSource{Provider: "booking", Price: 95, Currency: "USD", PriceBasis: PriceBasisRoomNightly})
	FinalizeHotelResultPriceTrust(&h, "USD", trustNow, nil)
	check(float64(95))
	if h.Sources[0].Provenance != "" {
		t.Fatal("marshaling changed the discovery row")
	}
}

func TestHotelPriceJSONLeavesZeroTransportFare(t *testing.T) {
	raw, err := json.Marshal(PriceSource{Provider: "bus", Currency: "USD"})
	var fare map[string]any
	if err != nil || json.Unmarshal(raw, &fare) != nil || fare["price"] != float64(0) {
		t.Errorf("non-hotel zero changed: %s", raw)
	}
}
