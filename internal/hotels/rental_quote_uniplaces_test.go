package hotels

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func uniplacesQuoteFixture(t *testing.T) map[string]any {
	return rentalTestJSON(t, `{"offerAggregate":{"accommodation_offer":{"id":157172,"version":37,"reference_price":{"amount":39500,"currency_code":"EUR"},"requisites":{"conditions":{"minimum_nights":28,"max_guests":1}},"contract":{"landlord_policies":{"costs":{"items":null}}},"costs":{"bills":{"maximum":{"capped":false},"water":{"included":true,"maximum":{"capped":false}},"electricity":{"included":true,"maximum":{"capped":false}},"gas":{"included":true,"maximum":{"capped":false}},"internet":{"included":true,"maximum":{"capped":false}}},"services":{"cleaning":{"type":"","periodicity":""}}},"availabilities":{"standard_unitary":{"available_periods":[{"start_date":"2027-01-01","end_date":"2027-12-31"}]}}}},"priceDetails":{"request":{"offer_id":157172,"offer_version":37,"guests":1,"move_in_out":{"start":"2027-03-01 00:00:00","end":"2027-03-31 00:00:00"}},"data":{"start_end":{"start":"2027-03-01 00:00:00","end":"2027-03-31 00:00:00"},"contract_value":{"amount":39500,"currency_code":"EUR"},"fee":{"values":{"total":{"amount":31600,"currency_code":"EUR"}}},"commission":{"values":{"total":{"amount":99999,"currency_code":"EUR"}}},"admin_fee":{"value":{"amount":1200,"currency_code":"EUR"},"exact_value":true},"deposit":{"pay_to":"accommodation-provider","value":{"amount":50000,"currency_code":"EUR"}},"payments":{"on_booking":{"amount":71100,"currency_code":"EUR"},"on_move_in":{"amount":51200,"currency_code":"EUR"},"during_stay":{"amount":0,"currency_code":"EUR"}},"rents":{"items":[{"year":2027,"month":3,"value":{"amount":39500,"currency_code":"EUR"}}]}}}}`)
}

func uniplacesQuoteHTML(t *testing.T, offer map[string]any) []byte {
	t.Helper()
	page := map[string]any{"props": map[string]any{"pageProps": map[string]any{"initialState": map[string]any{"offer": offer}}}}
	body, err := json.Marshal(page)
	if err != nil {
		t.Fatal(err)
	}
	return []byte(`<link rel="canonical" href="https://www.uniplaces.com/accommodation/lisbon/157172"><meta property="og:title" content="Room"><script id="__NEXT_DATA__">` + string(body) + `</script>`)
}

func TestRentalUniplacesUsesAnonymousDatedSSRFor28And31Nights(t *testing.T) {
	for _, tc := range []struct {
		in, out, inclusive string
		month, nights      int
	}{
		{"2027-02-01", "2027-03-01", "2027-02-28", 2, 28}, {"2027-03-01", "2027-04-01", "2027-03-31", 3, 31},
	} {
		t.Run(tc.in, func(t *testing.T) {
			state := uniplacesQuoteFixture(t)
			request := rentalPath(state, "priceDetails", "request", "move_in_out")
			request["start"], request["end"] = tc.in, tc.inclusive
			contract := rentalPath(state, "priceDetails", "data", "start_end")
			contract["start"], contract["end"] = tc.in, tc.inclusive
			rows := rentalPath(state, "priceDetails", "data", "rents")["items"].([]any)
			rentalMap(rows[0])["month"] = float64(tc.month)
			// An available period ending on the last charged day covers checkout.
			availability := rentalPath(state, "offerAggregate", "accommodation_offer", "availabilities", "standard_unitary")
			availability["available_periods"] = []any{map[string]any{"start_date": tc.in, "end_date": tc.inclusive}}
			requests := 0
			rentalMockHTTP(t, func(r *http.Request) string {
				requests++
				if r.Method != http.MethodGet || r.URL.Host != "www.uniplaces.com" || r.URL.Path != "/accommodation/lisbon/157172" || r.URL.Query().Get("move-in") != tc.in ||
					r.URL.Query().Get("move-out") != tc.inclusive || r.URL.Query().Get("guests") != "1" || r.Header.Get("Authorization") != "" {
					t.Fatalf("unexpected public offer request: %s", r.URL)
				}
				return string(uniplacesQuoteHTML(t, state))
			})
			facts, err := RentalListingDetailsForStay(context.Background(), models.SourceRef{Source: "uniplaces", ID: "157172", URL: "https://www.uniplaces.com/accommodation/lisbon/157172"}, RentalDetailOptions{CheckIn: tc.in, CheckOut: tc.out, Adults: 1, Rooms: 1})
			stay := rentalMap(facts["stay_quote"])
			if stay["upfront_payment"] != 711.0 || stay["move_in_payment"] != 512.0 || stay["during_stay_payment"] != 0.0 {
				t.Fatalf("payment stages are not in major currency units: %+v", stay)
			}
			if err != nil || requests != 1 || facts["stay_price_verified"] != true || facts["quote_error"] != nil || facts["calendar_matches_request"] != true || stay["total_price"] != float64(723) || stay["nights"] != tc.nights {
				t.Fatalf("dated full-price SSR failed: %+v err=%v requests=%d", facts, err, requests)
			}
			if rentalMap(facts["security_deposit"])["amount"] != float64(500) || stay["source_rent_total"] != float64(395) || stay["deposits_included"] != false {
				t.Fatalf("rent, commission or deposit counted incorrectly: %+v", facts)
			}
		})
	}
}

func TestRentalUniplacesRejectsWrongIdentityDatesCurrencyAndSchedule(t *testing.T) {
	ref := models.SourceRef{Source: "uniplaces", ID: "157172", URL: "https://www.uniplaces.com/accommodation/lisbon/157172"}
	opts := RentalDetailOptions{CheckIn: "2027-03-01", CheckOut: "2027-04-01", Adults: 1, Rooms: 1}
	for _, tc := range []struct {
		name string
		edit func(map[string]any)
	}{
		{"wrong offer", func(s map[string]any) { rentalPath(s, "offerAggregate", "accommodation_offer")["id"] = float64(999) }},
		{"wrong request offer", func(s map[string]any) { rentalPath(s, "priceDetails", "request")["offer_id"] = float64(999) }},
		{"wrong version", func(s map[string]any) { rentalPath(s, "priceDetails", "request")["offer_version"] = float64(36) }},
		{"missing versions", func(s map[string]any) {
			delete(rentalPath(s, "priceDetails", "request"), "offer_version")
			delete(rentalPath(s, "offerAggregate", "accommodation_offer"), "version")
		}},
		{"wrong guests", func(s map[string]any) { rentalPath(s, "priceDetails", "request")["guests"] = float64(2) }},
		{"wrong source end", func(s map[string]any) { rentalPath(s, "priceDetails", "request", "move_in_out")["end"] = "2027-04-01" }},
		{"malformed echoed date", func(s map[string]any) {
			rentalPath(s, "priceDetails", "request", "move_in_out")["end"] = "2027-03-31-invalid"
		}},
		{"wrong quote currency", func(s map[string]any) {
			rentalPath(s, "priceDetails", "data", "fee", "values", "total")["currency_code"] = "USD"
		}},
		{"missing admin amount", func(s map[string]any) { delete(rentalPath(s, "priceDetails", "data", "admin_fee", "value"), "amount") }},
		{"wrong payment sum", func(s map[string]any) {
			rentalPath(s, "priceDetails", "data", "payments", "on_booking")["amount"] = float64(71101)
		}},
		{"missing rent month", func(s map[string]any) { rentalPath(s, "priceDetails", "data", "rents")["items"] = []any{} }},
		{"contract too short", func(s map[string]any) { rentalPath(s, "priceDetails", "data", "start_end")["end"] = "2027-03-30" }},
		{"wrong rent sum", func(s map[string]any) {
			rentalMap(rentalPath(s, "priceDetails", "data", "rents")["items"].([]any)[0])["value"] = map[string]any{"amount": float64(39000), "currency_code": "EUR"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := uniplacesQuoteFixture(t)
			tc.edit(state)
			facts := map[string]any{}
			if err := rentalUniplacesQuote(facts, ref, uniplacesQuoteHTML(t, state), opts); err == nil || facts["stay_price_verified"] == true || rentalMap(facts["stay_quote"])["total_price"] != nil {
				t.Fatalf("inconsistent quote accepted: %+v err=%v", facts, err)
			}
		})
	}
}

func TestRentalUniplacesKeepsBilledContractPeriodAndUnknownCosts(t *testing.T) {
	state := uniplacesQuoteFixture(t)
	quote := rentalPath(state, "priceDetails", "data")
	offer := rentalPath(state, "offerAggregate", "accommodation_offer")
	quote["start_end"] = map[string]any{"start": "2027-03-01", "end": "2027-05-31"}
	quote["contract_value"] = map[string]any{"amount": float64(118500), "currency_code": "EUR"}
	rentalPath(quote, "payments")["during_stay"] = map[string]any{"amount": float64(79000), "currency_code": "EUR"}
	rows := []any{}
	for month := 3; month <= 5; month++ {
		rows = append(rows, map[string]any{"year": float64(2027), "month": float64(month), "value": map[string]any{"amount": float64(39500), "currency_code": "EUR"}})
	}
	rentalPath(quote, "rents")["items"] = rows
	opts := RentalDetailOptions{CheckIn: "2027-03-20", CheckOut: "2027-05-21", Adults: 1, Rooms: 1}
	facts := map[string]any{}
	if err := applyUniplacesQuote(facts, quote, offer, opts); err != nil {
		t.Fatal(err)
	}
	stay := rentalMap(facts["stay_quote"])
	if stay["total_price"] != float64(1513) || stay["check_in"] != opts.CheckIn || stay["check_out"] != opts.CheckOut || stay["contract_start_date"] != "2027-03-01" || stay["contract_end_date_inclusive"] != "2027-05-31" {
		t.Fatalf("charged contract period confused with requested stay: %+v", facts)
	}
	rentalPath(offer, "costs", "bills", "electricity", "maximum")["capped"] = true
	facts = map[string]any{}
	if err := applyUniplacesQuote(facts, quote, offer, opts); err != nil || facts["quote_status"] != "partial" || facts["stay_price_verified"] != false || rentalMap(facts["stay_quote"])["known_cost_total"] != float64(1513) || rentalMap(facts["stay_quote"])["total_price"] != nil {
		t.Fatalf("unknown utility usage became a full verified price: %+v err=%v", facts, err)
	}
}

func TestRentalUniplacesMissingCleaningTermsStayPartial(t *testing.T) {
	for _, cleaning := range []any{nil, map[string]any{}, map[string]any{"type": nil, "periodicity": nil}, map[string]any{"type": ""}, map[string]any{"type": "included", "periodicity": float64(0)}} {
		state := uniplacesQuoteFixture(t)
		offer := rentalPath(state, "offerAggregate", "accommodation_offer")
		rentalPath(offer, "costs", "services")["cleaning"] = cleaning
		facts := map[string]any{}
		if err := applyUniplacesQuote(facts, rentalPath(state, "priceDetails", "data"), offer, RentalDetailOptions{CheckIn: "2027-03-01", CheckOut: "2027-04-01", Adults: 1, Rooms: 1}); err != nil || facts["quote_status"] != "partial" || facts["stay_price_verified"] != false || rentalMap(facts["stay_quote"])["total_price"] != nil {
			t.Fatalf("missing/malformed cleaning terms became zero: terms=%+v facts=%+v err=%v", cleaning, facts, err)
		}
	}
}
