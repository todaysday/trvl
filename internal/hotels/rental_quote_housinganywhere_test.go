package hotels

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func housingAnywhereEstimateFixture(t *testing.T) map[string]any {
	return rentalTestJSON(t, `{"startDate":"2027-03-01T00:00:00Z","endDate":"2027-03-31T00:00:00Z","currency":"EUR","contractValue":105000,"tenantFee":31500,"firstInstalment":105000,"bookingAmount":136500,"instalments":[],"isEstimated":true,"costs":{"security-deposit":{"value":25000,"payableBy":"tenant","payableAt":"move-in","required":true,"refundable":true,"isEstimated":false},"administration-fee":{"value":12000,"payableBy":"tenant","payableAt":"move-in","required":true,"refundable":false,"isEstimated":false},"electricity-bill":{"value":7000,"payableBy":"tenant","payableAt":"monthly","required":true,"refundable":false,"isEstimated":false},"final-cleaning":{"value":22000,"payableBy":"tenant","payableAt":"move-in","required":false,"refundable":false,"isEstimated":false}}}`)
}

func TestRentalHousingAnywhereFullEstimateKeepsUnresolvedCosts(t *testing.T) {
	opts := RentalDetailOptions{CheckIn: "2027-03-01", CheckOut: "2027-04-01", Adults: 1, Rooms: 1}
	facts := map[string]any{"lease_terms": map[string]any{"currency": "EUR"}}
	if err := applyHousingAnywhereQuote(facts, housingAnywhereEstimateFixture(t), opts); err != nil {
		t.Fatal(err)
	}
	stay := rentalMap(facts["stay_quote"])
	if stay["source_rent_total"] != float64(1050) || stay["known_cost_total"] != float64(1485) || stay["total_price"] != nil || stay["nightly_price"] != nil ||
		facts["stay_price_verified"] != false || facts["quote_status"] != "estimate" || stay["source_is_estimated"] != true || stay["published_mandatory_costs_known"] != false {
		t.Fatalf("estimate became a verified/all-in price: %+v", facts)
	}
	if len(stay["unresolved_costs"].([]map[string]any)) != 1 || rentalMap(facts["security_deposit"])["amount"] != float64(250) || len(stay["other_published_costs"].([]map[string]any)) != 1 {
		t.Fatalf("unknown recurring costs, optional costs or deposit were lost: %+v", facts)
	}
}

func TestRentalHousingAnywhereRejectsMismatchedEstimate(t *testing.T) {
	opts := RentalDetailOptions{CheckIn: "2027-03-01", CheckOut: "2027-04-01", Adults: 1, Rooms: 1}
	for _, tc := range []struct {
		name string
		edit func(map[string]any)
	}{
		{"wrong start", func(q map[string]any) { q["startDate"] = "2027-03-02" }},
		{"exclusive end passed through", func(q map[string]any) { q["endDate"] = "2027-04-01" }},
		{"wrong currency", func(q map[string]any) { q["currency"] = "USD" }},
		{"unreconciled rent", func(q map[string]any) { q["contractValue"] = float64(108500) }},
		{"unreconciled payment", func(q map[string]any) { q["bookingAmount"] = float64(105000) }},
		{"missing fee", func(q map[string]any) { delete(q, "tenantFee") }},
		{"fractional cents", func(q map[string]any) { q["tenantFee"] = 31500.5 }},
		{"nonfinite cents", func(q map[string]any) { q["tenantFee"] = math.NaN() }},
		{"unknown estimate status", func(q map[string]any) { delete(q, "isEstimated") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			quote := housingAnywhereEstimateFixture(t)
			tc.edit(quote)
			facts := map[string]any{"lease_terms": map[string]any{"currency": "EUR"}}
			if err := applyHousingAnywhereQuote(facts, quote, opts); err == nil || facts["stay_quote"] != nil || facts["stay_price_verified"] == true {
				t.Fatalf("invalid estimate accepted: %+v err=%v", facts, err)
			}
		})
	}
}

func TestRentalHousingAnywhereUsesAnonymousPropertyEstimate(t *testing.T) {
	ref := models.SourceRef{Source: "housinganywhere", ID: "ut1110548", URL: "https://housinganywhere.com/room/ut1110548/de/Berlin/rognitzstra-e"}
	requests := 0
	rentalMockHTTP(t, func(r *http.Request) string {
		requests++
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		if r.Method != http.MethodPost || r.URL.Host != "housinganywhere.com" || r.URL.Path != "/api/v2/bookings/rental-conditions/estimate" ||
			rentalNumber(rentalPath(payload, "source")["unitTypeId"]) != 1110548 || payload["startDate"] != "2027-03-01" || payload["endDate"] != "2027-03-31" ||
			r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Fatalf("unexpected quote request: %s %+v", r.URL, payload)
		}
		encoded, _ := json.Marshal(housingAnywhereEstimateFixture(t))
		return string(encoded)
	})
	facts := map[string]any{"lease_terms": map[string]any{"currency": "EUR"}}
	if err := rentalHousingAnywhereQuote(context.Background(), facts, ref, RentalDetailOptions{CheckIn: "2027-03-01", CheckOut: "2027-04-01", Adults: 1, Rooms: 1}); err != nil || requests != 1 {
		t.Fatalf("property estimate failed: %+v %v requests=%d", facts, err, requests)
	}
	facts["available"] = false
	if err := rentalHousingAnywhereQuote(context.Background(), facts, ref, RentalDetailOptions{}); err != nil || requests != 1 {
		t.Fatalf("unavailable listing fetched an estimate: %v requests=%d", err, requests)
	}
}

func TestRentalHousingAnywhereUsesPartialMonthAndRemainingInstalments(t *testing.T) {
	for _, tc := range []struct {
		name, in, out, inclusive string
		first, rent, payment     float64
		instalments              string
		nights                   int
	}{
		// The anonymous endpoint returned these amounts for the 28-night
		// Jan31-Feb28 period; a fixed 1050 monthly multiplication is wrong.
		{"partial month", "2027-01-31", "2027-02-28", "2027-02-27", 104637, 104637, 136137, `[]`, 28},
		{"remaining rent", "2027-03-01", "2027-06-01", "2027-05-31", 105000, 315000, 136500, `[{"amount":100000,"instalmentType":"rent","dueDate":"2027-03-31"},{"amount":110000,"instalmentType":"rent","dueDate":"2027-04-30"}]`, 92},
	} {
		t.Run(tc.name, func(t *testing.T) {
			quote := housingAnywhereEstimateFixture(t)
			quote["startDate"], quote["endDate"] = tc.in, tc.inclusive
			quote["firstInstalment"], quote["contractValue"], quote["bookingAmount"] = tc.first, tc.rent, tc.payment
			quote["costs"] = map[string]any{}
			var instalments []any
			if err := json.Unmarshal([]byte(tc.instalments), &instalments); err != nil {
				t.Fatal(err)
			}
			quote["instalments"] = instalments
			facts := map[string]any{"lease_terms": map[string]any{"currency": "EUR"}}
			if err := applyHousingAnywhereQuote(facts, quote, RentalDetailOptions{CheckIn: tc.in, CheckOut: tc.out, Adults: 1, Rooms: 1}); err != nil || rentalPath(facts, "stay_quote")["source_rent_total"] != tc.rent/100 || rentalPath(facts, "stay_quote")["known_cost_total"] != (tc.rent+31500)/100 || rentalPath(facts, "stay_quote")["nights"] != tc.nights {
				t.Fatalf("source full-period schedule was replaced with a monthly/first payment: %+v err=%v", facts, err)
			}
		})
	}
}

func TestRentalHousingAnywhereMissingMandatoryAmountRemainsUnknown(t *testing.T) {
	quote := housingAnywhereEstimateFixture(t)
	delete(rentalPath(quote, "costs", "administration-fee"), "value")
	facts := map[string]any{"lease_terms": map[string]any{"currency": "EUR"}}
	if err := applyHousingAnywhereQuote(facts, quote, RentalDetailOptions{CheckIn: "2027-03-01", CheckOut: "2027-04-01", Adults: 1, Rooms: 1}); err != nil {
		t.Fatal(err)
	}
	stay := rentalMap(facts["stay_quote"])
	unresolved := stay["unresolved_costs"].([]map[string]any)
	if len(unresolved) != 2 || unresolved[0]["name"] != "administration-fee" || unresolved[0]["amount"] != nil || stay["known_cost_total"] != float64(1365) || stay["published_mandatory_costs_known"] != false {
		t.Fatalf("missing required admin fee became zero: %+v", facts)
	}
}

func TestRentalInclusiveDatesKeep28And31NightPeriods(t *testing.T) {
	for _, tc := range []struct{ out, last string }{
		{"2027-03-01", "2027-02-28"}, {"2027-04-01", "2027-03-31"}, {"2028-03-01", "2028-02-29"}, {"2027-02-28", "2027-02-27"},
	} {
		if got := rentalInclusiveEnd(tc.out); got != tc.last {
			t.Errorf("exclusive %s mapped to %s, want %s", tc.out, got, tc.last)
		}
	}
	for _, source := range []string{"housinganywhere", "wunderflats"} {
		if RentalQuoteSupported(source) || !RentalEstimateSupported(source) {
			t.Errorf("%s estimate advertised as a verified quote", source)
		}
	}
	if !RentalQuoteSupported("uniplaces") || RentalEstimateSupported("uniplaces") {
		t.Fatal("Uniplaces SSR quote capability is incorrect")
	}
}
