package mcp

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestQuoteOutputAmounts(t *testing.T) {
	for _, tt := range []struct{ code, raw, want string }{
		{"USD", "15.450000000000001", "15.45"},
		{"USD", "43.699999999999996", "43.7"},
		{"EUR", "23.69333333333333", "23.69"},
		{"USD", "1.005", "1.01"},
		{"USD", "-1.005", "-1.01"},
		{"KWD", "12.345", "12.345"},
		{"KWD", "12.3456", "12.346"},
		{"JPY", "1300.05", "1300"},
		{"USD", "0.42", "0.42"},
		{"USD", "0.001", "0.001"},
		{"USD", "0.0000001", "0.0000001"},
		{"", "123.456", "123.456"},
		{"???", "123.456", "123.456"},
	} {
		if got := quoteAmount(tt.raw, tt.code, false); got != tt.want {
			t.Errorf("%s %s = %s, want %s", tt.code, tt.raw, got, tt.want)
		}
	}
}

func TestQuoteOutputRoutedReply(t *testing.T) {
	input := map[string]any{"currency": "USD", "price": 1.005, "checked_at": time.Time{}}
	row := map[string]any{
		"currency": "USD", "price": 15.450000000000001, "nightly_price": 23.69333333333333,
		"total_price": 43.699999999999996, "price_delta_pct": 33.33333333333333, "checked_at": time.Time{}, "check_in": "0001-01-01",
		"expires_at": "2026-01-01T00:00:00Z", "name": "0001-01-01", "rating": 0,
		"lat": 13.3333333333, "count": 0, "taxes_and_fees": 0, "amount_id": 12345678901234567,
		"sources": []any{
			map[string]any{"price": 1.005, "taxes_and_fees": 0.0001},
			map[string]any{"price": 2.345, "currency": "KWD", "comparable_price": 2.345, "comparable_currency": "USD"},
		},
		"source_ref": map[string]any{"source": "pricewin"},
		"details": map[string]any{
			"rooms": []any{input}, "prices": []any{input}, "raw": input,
			"seller_quotes": []any{map[string]any{"currency": "USD", "price": 2.345, "price_verified": false}},
		},
	}
	out := callStub(t, func(context.Context, map[string]any, ElicitFunc, SamplingFunc, ProgressFunc) ([]ContentBlock, any, error) {
		blocks, err := buildAnnotatedContentBlocks("Summary", row)
		return blocks, travelSmartResult{DispatchedTo: "get_details", Params: input, Result: row}, err
	})
	resp := out["result"].(map[string]any)
	wrapped := resp["structuredContent"].(map[string]any)
	got := wrapped["result"].(map[string]any)
	for k, want := range map[string]any{
		"price": json.Number("15.45"), "nightly_price": json.Number("23.69"), "total_price": json.Number("43.7"),
		"name": "0001-01-01", "price_delta_pct": json.Number("33.33"), "expires_at": "2026-01-01T00:00:00Z", "rating": json.Number("0"),
		"lat": json.Number("13.3333333333"), "count": json.Number("0"), "taxes_and_fees": json.Number("0"),
		"amount_id": json.Number("12345678901234567"),
	} {
		if got[k] != want {
			t.Errorf("%s = %v, want %v", k, got[k], want)
		}
	}
	if hasKey(got, "check_in") || hasKey(got, "checked_at") || row["nightly_price"] != 23.69333333333333 || !hasKey(row, "checked_at") {
		t.Fatal("zero dates survived or the original provider data was changed")
	}
	sources := got["sources"].([]any)
	s1, s2 := sources[0].(map[string]any), sources[1].(map[string]any)
	if s1["price"] != json.Number("1.01") || s1["taxes_and_fees"] != json.Number("0.0001") || s2["price"] != json.Number("2.345") || s2["comparable_price"] != json.Number("2.35") {
		t.Errorf("compact or converted price precision lost: %v", sources)
	}
	details := got["details"].(map[string]any)
	seller := details["seller_quotes"].([]any)[0].(map[string]any)
	if seller["price"] != json.Number("2.35") || seller["price_verified"] != false {
		t.Errorf("normalized seller quote = %v", seller)
	}
	for _, item := range []any{wrapped["params"], details["raw"], details["rooms"].([]any)[0], details["prices"].([]any)[0]} {
		raw := item.(map[string]any)
		if raw["price"] != json.Number("1.005") || raw["checked_at"] != "0001-01-01T00:00:00Z" {
			t.Errorf("modified input or raw details: %v", raw)
		}
	}
	mirror := resp["content"].([]any)[1].(map[string]any)["text"].(string)
	dec := json.NewDecoder(strings.NewReader(mirror))
	dec.UseNumber()
	var copy map[string]any
	if err := dec.Decode(&copy); err != nil || !reflect.DeepEqual(copy, got) {
		t.Errorf("routed assistant JSON disagrees with structuredContent: %v %s", err, mirror)
	}
}

func TestQuoteOutputMissingAndFreeFares(t *testing.T) {
	for _, tt := range []struct {
		row any
		key string
	}{
		{models.FlightResult{PriceProvenance: models.PriceUnavailable}, "price"},
		{models.GroundRoute{PriceProvenance: models.PriceUnavailable}, "price"},
		{models.RouteItinerary{PriceProvenance: models.PriceUnavailable}, "total_price"},
		{models.PriceSource{Provenance: models.PriceUnavailable}, "price"},
		{models.TransferOption{PriceUnavailable: true}, "total_price"},
	} {
		tree, err := sanitizeStructured(tt.row)
		if err != nil {
			t.Fatal(err)
		}
		presentQuoteOutput(tree, nil)
		if price, ok := tree.(map[string]any)[tt.key]; !ok || price != nil {
			t.Errorf("%T.%s = %v, want explicit null", tt.row, tt.key, price)
		}
	}
	schedule := map[string]any{"mode": "bus", "price": json.Number("0")}
	free := map[string]any{"mode": "walk", "price": json.Number("0"), "currency": "EUR"}
	quoted := map[string]any{"mode": "train", "price": json.Number("19.111"), "currency": "EUR"}
	r := map[string]any{
		"price_provenance": "unavailable", "total_duration": 45, "total_price": json.Number("0"),
		"legs": []any{schedule, free, quoted},
	}
	presentQuoteOutput(r, nil)
	if schedule["price"] != nil || free["price"] != json.Number("0") || quoted["price"] != json.Number("19.11") {
		t.Errorf("invalid leg fares: %v", r)
	}
}

func TestQuoteOutputSummaries(t *testing.T) {
	f := flightSummary(&models.FlightSearchResult{Success: true, Count: 2, Flights: []models.FlightResult{
		{Price: 0.42, Currency: "USD", Stops: 1},
		{Price: 1.005, Currency: "USD", Stops: 0},
	}}, "A", "B")
	if !strings.Contains(f, "USD0.42") || !strings.Contains(f, "Nonstop options from USD1.01") {
		t.Errorf("flight summary = %s", f)
	}
	h := hotelSummaryText(&models.HotelSearchResult{Success: true, Count: 1, Hotels: []models.HotelResult{
		{Name: "Test", Price: 0.42, NightlyPrice: 0.42, TotalPrice: 1.26, Currency: "USD"},
	}}, "A")
	if !strings.Contains(h, "USD0.42/night") || !strings.Contains(h, "USD1.26") {
		t.Errorf("hotel summary = %s", h)
	}
	if label := groundPriceLabel(models.GroundRoute{Price: 0.001, Currency: "KWD", PriceProvenance: models.PriceLive}); label != "KWD 0.001" {
		t.Errorf("ground price label = %s", label)
	}
	r := buildRouteSummary(&models.RouteSearchResult{Count: 1, Itineraries: []models.RouteItinerary{{PriceProvenance: models.PriceUnavailable}}})
	if !strings.Contains(r, "price unavailable") {
		t.Errorf("route summary = %s", r)
	}
}

func TestQuoteOutputNoZeroTimestamps(t *testing.T) {
	for _, row := range []any{models.AccommodationOffer{}, models.RoomInventoryQuote{}, models.AccommodationEvidence{}, hotelVerifiedRate{}} {
		raw, err := json.Marshal(row)
		if err != nil || strings.Contains(string(raw), "0001-01-01") {
			t.Errorf("%T has a zero timestamp: %v %s", row, err, raw)
		}
	}
}
