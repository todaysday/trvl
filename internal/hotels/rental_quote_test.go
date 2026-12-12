package hotels

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
)

type rentalQuoteTransport func(*http.Request) (*http.Response, error)

func (f rentalQuoteTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func rentalMockHTTP(t *testing.T, handler func(*http.Request) string) {
	t.Helper()
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	http.DefaultTransport = rentalQuoteTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(handler(r))), Request: r}, nil
	})
}

func rentalTestJSON(t *testing.T, raw string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestRentalLandingUsesFullDatedSchedule(t *testing.T) {
	opts := RentalDetailOptions{CheckIn: "2027-04-01", CheckOut: "2027-05-01", Adults: 3, Rooms: 1, Pets: 1}
	facts := map[string]any{}
	rentalRequestedStay(facts, opts, opts.CheckOut)
	quote := rentalTestJSON(t, `{"home_slug":"a-home","start_date":"2027-04-01","end_date":"2027-05-01","available":true,"currency":"USD","total_monthly":2400,"display_price_with_discount":2618,"charge_schedule":{"total_cost":2617.82},"price_note":"All fees except taxes"}`)
	if err := applyLandingQuote(facts, "a-home", quote, opts); err != nil {
		t.Fatal(err)
	}
	stay := rentalMap(facts["stay_quote"])
	if stay["total_price"] != 2617.82 || stay["taxes_included"] != false || stay["occupancy_verified"] != false || stay["pets_verified"] != false || facts["availability_checked"] != true {
		t.Fatalf("incorrect Landing quote: %+v", facts)
	}
	for key, value := range map[string]any{"home_slug": "another", "end_date": "2027-04-30", "start_date": "2027-04-02"} {
		original := quote[key]
		quote[key] = value
		if err := applyLandingQuote(map[string]any{}, "a-home", quote, opts); err == nil {
			t.Errorf("accepted mismatching %s", key)
		}
		quote[key] = original
	}
	quote["available"] = false
	unavailable := map[string]any{}
	if err := applyLandingQuote(unavailable, "a-home", quote, opts); err != nil || unavailable["stay_quote"] != nil {
		t.Fatalf("unavailable home received a quote: %+v %v", unavailable, err)
	}
}

func TestRentalLandingExtendsOnlyMonthlyLeaseAndAvoidsMultiUnitQuote(t *testing.T) {
	ref := models.SourceRef{Source: "landing", ID: "landing-12", URL: "https://www.hellolanding.com/homes/a-home"}
	requests := 0
	rentalMockHTTP(t, func(r *http.Request) string {
		requests++
		switch r.URL.Path {
		case "/api/public/homes/a-home":
			return `{"slug":"a-home","name":"Home","photos":[{"url":"https://cdn.example.org/home.jpg"}]}`
		case "/api/public/homes/a-home/quote":
			if r.URL.Query().Get("check_in") != "2027-01-31" || r.URL.Query().Get("check_out") != "2027-02-28" {
				t.Fatalf("wrong monthly lease query: %s", r.URL)
			}
			return `{"home_slug":"a-home","start_date":"2027-01-31","end_date":"2027-02-28","available":true,"currency":"USD","charge_schedule":{"total_cost":2000}}`
		default:
			t.Fatalf("unexpected broad lookup: %s", r.URL)
			return ""
		}
	})
	opts := RentalDetailOptions{CheckIn: "2027-01-31", CheckOut: "2027-02-22", Adults: 2, Rooms: 1}
	facts, err := RentalListingDetailsForStay(context.Background(), ref, opts)
	if err != nil || requests != 2 || rentalMap(facts["checked_stay"])["requested_check_out"] != opts.CheckOut || rentalMap(facts["stay_quote"])["nights"] != 28 {
		t.Fatalf("monthly dates lost: %+v %v requests=%d", facts, err, requests)
	}
	requests, opts.Rooms = 0, 2
	facts, err = RentalListingDetailsForStay(context.Background(), ref, opts)
	if err != nil || requests != 1 || facts["stay_quote"] != nil || facts["stay_price_verified"] != false {
		t.Fatalf("quoted multiple units: %+v %v requests=%d", facts, err, requests)
	}
}

func TestRentalBluegroundCalendarGatesFullRentBreakdown(t *testing.T) {
	ref := models.SourceRef{Source: "blueground", ID: "327", URL: "https://www.theblueground.com/p/furnished-apartments/ath-327"}
	body := []byte(`Blueground.pageData={property:{"id":11826,"maxGuestCount":2,"bookingCalendar":{"options":[{"checkIn":"2027-03-01","minCheckOut":"2027-04-01","maxCheckOut":"2027-09-01","minStayNights":31}]}}};`)
	opts := RentalDetailOptions{CheckIn: "2027-03-01", CheckOut: "2027-04-01", Adults: 2, Rooms: 1}
	requests := 0
	rentalMockHTTP(t, func(r *http.Request) string {
		requests++
		if r.URL.Path != "/api/sp/property/11826/rent-breakdown" || r.URL.Query().Get("currency") != "USD" || r.URL.Query().Get("checkOut") != opts.CheckOut {
			t.Fatalf("wrong direct quote query: %s", r.URL)
		}
		return `{"currency":"USD","totalAmount":1100,"lineItems":[{"itemName":"RENT","itemAmount":1000,"itemTotal":1033.33,"childItems":[{"itemTotal":999}]},{"itemName":"UTILITIES","itemAmount":100,"itemTotal":103.33}]}`
	})
	facts := map[string]any{}
	rentalRequestedStay(facts, opts, opts.CheckOut)
	if err := rentalBluegroundQuote(context.Background(), facts, ref, body, opts); err != nil {
		t.Fatal(err)
	}
	if total := rentalNumber(rentalMap(facts["stay_quote"])["total_price"]); math.Abs(total-1136.66) > .00001 || rentalMap(facts["stay_quote"])["source_rent_total"] != 1033.33 || requests != 1 || facts["availability_checked"] != true {
		t.Fatalf("monthly/child values counted incorrectly: %+v, requests=%d", facts, requests)
	}
	for _, bad := range []RentalDetailOptions{
		{CheckIn: "2027-03-02", CheckOut: "2027-04-02", Adults: 2, Rooms: 1},
		{CheckIn: "2027-03-01", CheckOut: "2027-03-25", Adults: 2, Rooms: 1},
		{CheckIn: "2027-03-01", CheckOut: "2027-04-01", Adults: 3, Rooms: 1},
	} {
		facts = map[string]any{}
		if err := rentalBluegroundQuote(context.Background(), facts, ref, body, bad); err != nil || requests != 1 || facts["available"] != false || facts["stay_quote"] != nil {
			t.Fatalf("unavailable period/party fetched a price: %+v, %v requests=%d", facts, err, requests)
		}
	}
}

func TestRentalFlatioUsesExactOfferTotalAndSeparateDeposit(t *testing.T) {
	ref := models.SourceRef{Source: "flatio", ID: "103880", URL: "https://www.flatio.com/rent/room/103880-lisbon"}
	opts := RentalDetailOptions{CheckIn: "2027-03-01", CheckOut: "2027-04-01", Adults: 1, Rooms: 1}
	calendar := map[string]any{}
	for day, _ := time.Parse(time.DateOnly, opts.CheckIn); day.Format(time.DateOnly) <= opts.CheckOut; day = day.AddDate(0, 0, 1) {
		calendar[day.Format(time.DateOnly)] = map[string]any{"available": true, "moveIn": true}
	}
	availability, _ := json.Marshal(map[string]any{"availabilityCalendar": calendar, "minRentDays": 5, "maxRentDays": 360})
	body := []byte(`<input id="dateFromInput" value="2027-03-01"><input id="dateToInput" value="2027-04-01"><script type="application/ld+json">{"@type":["Room","Product"],"url":"https://www.flatio.com/rent/room/103880-lisbon","occupancy":{"maxValue":1},"offers":{"url":"https://www.flatio.com/rent/room/103880-lisbon?from=2027-03-01&to=2027-04-01","availability":"https://schema.org/InStock","priceCurrency":"EUR","priceSpecification":[{"@type":"UnitPriceSpecification","price":630,"priceCurrency":"EUR"},{"@type":"CompoundPriceSpecification","name":"In total","price":772,"priceCurrency":"EUR","priceComponent":[{"name":"Rent per stay","price":671},{"name":"Service fee","price":101}]}],"additionalProperty":[{"propertyID":"securityDeposit","value":250,"unitText":"EUR"}]}}</script><script id="offerAvailabilityData">` + string(availability) + `</script>`)
	facts := map[string]any{}
	rentalRequestedStay(facts, opts, opts.CheckOut)
	if err := rentalFlatioQuote(facts, ref, body, opts); err != nil || rentalMap(facts["stay_quote"])["total_price"] != float64(772) || rentalMap(facts["stay_quote"])["source_rent_total"] != 671.0 || rentalMap(facts["security_deposit"])["amount"] != float64(250) || facts["available"] != true {
		t.Fatalf("Flatio monthly teaser used as total: %+v %v", facts, err)
	}
	opts.Adults = 2
	facts = map[string]any{}
	if err := rentalFlatioQuote(facts, ref, body, opts); err != nil || facts["available"] != false || facts["stay_quote"] != nil {
		t.Fatalf("single room quoted for two guests: %+v %v", facts, err)
	}
	opts.Adults, opts.CheckOut = 1, "2027-03-25"
	if err := rentalFlatioQuote(map[string]any{}, ref, body, opts); err == nil {
		t.Fatal("Flatio silently changed the requested period")
	}
}

func TestRentalAnyplaceUsesFullCalculatorPeriod(t *testing.T) {
	opts := RentalDetailOptions{CheckIn: "2027-03-01", CheckOut: "2027-04-01", Adults: 2, Rooms: 1}
	quote := rentalTestJSON(t, `{"totalDurationPrice":{"amount":8023.43,"currency":"USD"},"isPayInFull":true,"scheduledRents":[{"date":"2027-03-01","numberOfNights":30},{"date":"2027-03-31","numberOfNights":1}],"initialPayment":{"displayCurrency":{"monthlyAmount":7363,"totalAmount":7778,"currency":"USD","deposit":100}},"payInFull":{"displayCurrency":{"currency":"USD","deposit":100,"totalAmount":8023.43,"roomCharges":[{"title":"Cleaning","amount":415}],"taxes":[]}}}`)
	facts := map[string]any{"room_occupancy_verified": true}
	if err := applyAnyplaceQuote(facts, quote, opts); err != nil || rentalMap(facts["stay_quote"])["total_price"] != 7923.43 || rentalMap(facts["stay_quote"])["booking_total"] != 8023.43 || rentalMap(facts["security_deposit"])["amount"] != float64(100) {
		t.Fatalf("Anyplace did not retain full booking total/deposit: %+v %v", facts, err)
	}
	if rentalMap(facts["stay_quote"])["upfront_payment"] != 8023.43 {
		t.Fatalf("pay in full must include the deposit at booking: %+v", facts)
	}
	for _, refundable := range []bool{true, false} {
		part := rentalPath(quote, "payInFull", "displayCurrency")
		part["petFee"] = map[string]any{"amount": float64(20), "deposit": float64(50), "depositRefundable": refundable}
		facts = map[string]any{}
		want := 7923.43
		if refundable {
			want -= 50
		}
		if err := applyAnyplaceQuote(facts, quote, opts); err != nil || rentalMap(facts["stay_quote"])["total_price"] != want {
			t.Fatalf("pet deposit double-counted or non-refundable fee removed: %+v %v", facts, err)
		}
	}
	part := rentalPath(quote, "payInFull", "displayCurrency")
	part["totalAmount"] = float64(7000)
	facts = map[string]any{}
	if err := applyAnyplaceQuote(facts, quote, opts); err != nil || facts["quote_status"] != "partial" || rentalMap(facts["stay_quote"])["total_price"] != nil || rentalMap(facts["stay_quote"])["nightly_price"] != nil {
		t.Fatalf("unproven deposit coverage produced comparable rent: %+v %v", facts, err)
	}
	part["totalAmount"] = 8023.43
	delete(rentalMap(part["petFee"]), "depositRefundable")
	facts = map[string]any{}
	if err := applyAnyplaceQuote(facts, quote, opts); err != nil || facts["quote_status"] != "partial" || rentalMap(facts["stay_quote"])["total_price"] != nil {
		t.Fatalf("unknown pet refundability treated as known: %+v %v", facts, err)
	}
	quote["scheduledRents"].([]any)[1].(map[string]any)["date"] = "2027-04-03"
	if err := applyAnyplaceQuote(map[string]any{}, quote, opts); err == nil {
		t.Fatal("accepted disconnected payment periods")
	}
}

func TestRentalAnyplaceUpfrontRequiresReconciledInstallments(t *testing.T) {
	opts := RentalDetailOptions{CheckIn: "2027-03-01", CheckOut: "2027-04-01", Adults: 2, Rooms: 1}
	quote := rentalTestJSON(t, `{"totalDurationPrice":{"amount":1500,"currency":"USD"},"isPayInFull":false,"scheduledRents":[{"date":"2027-03-01","numberOfNights":30,"displayCurrency":{"currency":"USD","rent":1400}},{"date":"2027-03-31","numberOfNights":1,"displayCurrency":{"currency":"USD","rent":100}}],"initialPayment":{"displayCurrency":{"currency":"USD","totalAmount":1400,"deposit":200}}}`)
	facts := map[string]any{}
	if err := applyAnyplaceQuote(facts, quote, opts); err != nil || rentalMap(facts["stay_quote"])["upfront_payment"] != 1400.0 || rentalMap(facts["stay_quote"])["total_price"] != 1300.0 {
		t.Fatalf("wrong upfront payment or stay cost: %+v %v", facts, err)
	}
	rentalPath(quote, "initialPayment", "displayCurrency")["totalAmount"] = 1401.0
	facts = map[string]any{}
	if err := applyAnyplaceQuote(facts, quote, opts); err != nil || facts["quote_status"] != "partial" || rentalMap(facts["stay_quote"])["upfront_payment"] != nil {
		t.Fatalf("unreconciled schedule returned a payment: %+v %v", facts, err)
	}
}

func TestRentalAnyplacePassesPartyAndNativeUSD(t *testing.T) {
	ref := models.SourceRef{Source: "anyplace", ID: "11717", URL: "https://www.anyplace.com/listings/san-francisco/flat-11717"}
	requests := 0
	rentalMockHTTP(t, func(r *http.Request) string {
		requests++
		if r.Method != http.MethodPost || r.URL.String() != "https://www.anyplace.com/api/graphql" || r.Header.Get("preferred-currency") != "USD" || r.Header.Get("X-Token") != "" {
			t.Fatalf("unexpected property query: %+v", r)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		variables := rentalMap(body["variables"])
		if strings.Contains(rentalText(body["query"]), "query RoomPage") {
			if variables["moveOutDate"] != "2027-04-01" || variables["moveInDate"] != "2027-03-01" {
				t.Fatalf("lost dates: %+v", variables)
			}
			return `{"data":{"propertyInfo":{"id":"11717","slug":"flat-11717","city":{"slug":"san-francisco"},"minimumStay":30,"maximumStay":365,"petsAllowed":true,"rooms":[{"id":"14480","available":true,"occupancyLimit":4}]}}}`
		}
		attrs := rentalMap(variables["rentCalculatorAttrs"])
		if attrs["numberOfGuests"] != float64(3) || attrs["numberOfPets"] != float64(1) || attrs["displayCurrency"] != "USD" || attrs["roomId"] != "14480" || attrs["useUserCredits"] != false {
			t.Fatalf("wrong party/currency in native calculator: %+v", attrs)
		}
		return `{"data":{"rentCalculator":{"totalDurationPrice":{"amount":8000,"currency":"USD"},"isPayInFull":true,"scheduledRents":[{"date":"2027-03-01","numberOfNights":31}],"payInFull":{"displayCurrency":{"currency":"USD","deposit":0}}}}}`
	})
	facts, err := RentalListingDetailsForStay(context.Background(), ref, RentalDetailOptions{CheckIn: "2027-03-01", CheckOut: "2027-04-01", Adults: 2, ChildrenAges: []int{8}, Pets: 1, Rooms: 1})
	if err != nil || requests != 2 || facts["stay_price_verified"] != true {
		t.Fatalf("native property+calculator lookup failed: %+v %v requests=%d", facts, err, requests)
	}
}

func TestRentalPublishedTermsDoNotInventFullPrices(t *testing.T) {
	opts := RentalDetailOptions{CheckIn: "2027-03-01", CheckOut: "2027-04-01", Adults: 2, Rooms: 1}
	ref := models.SourceRef{Source: "housinganywhere", ID: "ut1110548", URL: "https://housinganywhere.com/room/ut1110548/de/Berlin/rognitzstra-e"}
	body := []byte(`<script>window.__PRELOADED_STATE__=({"listing":{"entity":{"id":1110548,"freePlaces":2,"minimumStayMonths":1,"pricingType":"precise","pricingValues":{"precise":{"03-2027":105000,"04-2027":150000}},"currency":"EUR","costs":{"costs":{"security-deposit":{"value":25000,"required":true,"refundable":true}}},"bookablePeriods":[{"from":"2027-02-01T00:00:00Z","to":"2027-12-01T00:00:00Z"}],"exclusions":[{"from":"2027-03-20","to":"2027-03-24"}]}}});</script>`)
	facts := map[string]any{}
	rentalRequestedStay(facts, opts, opts.CheckOut)
	if err := rentalPublishedTerms(facts, ref, body, opts); err != nil || facts["stay_price_verified"] != false || facts["available"] != false || facts["pricing_schedule"] == nil || facts["costs"] == nil {
		t.Fatalf("published terms lost or rent fabricated: %+v %v", facts, err)
	}
	ref = models.SourceRef{Source: "uniplaces", ID: "157172", URL: "https://www.uniplaces.com/accommodation/lisbon/157172"}
	body = []byte(`<script id="__NEXT_DATA__">{"props":{"pageProps":{"initialState":{"offer":{"offerAggregate":{"accommodation_offer":{"id":157172,"requisites":{"conditions":{"minimum_nights":148,"max_guests":1}},"restrictions":{"gender":["males"]},"contract":{"deposit":{"value":{"amount":50000,"currency_code":"EUR"}}},"availabilities":{"standard_unitary":{"available_periods":[{"start_date":"2027-02-02 00:00:00","end_date":"2030-12-11 00:00:00"}]}}}}}}}}}</script>`)
	facts = map[string]any{}
	rentalRequestedStay(facts, opts, opts.CheckOut)
	if err := rentalPublishedTerms(facts, ref, body, opts); err != nil || facts["available"] != false || facts["lease_length_matches_request"] != false || facts["occupancy_matches_request"] != false || facts["stay_quote"] != nil {
		t.Fatalf("Uniplaces ignored lease/capacity: %+v %v", facts, err)
	}
}

func TestRentalOriginalDateValidatedBeforeLookup(t *testing.T) {
	ref := models.SourceRef{Source: "landing", URL: "https://www.hellolanding.com/homes/a-home"}
	var reads int
	rentalMockHTTP(t, func(r *http.Request) string {
		reads++
		if r.URL.Path == "/api/public/homes/a-home" {
			return `{"slug":"a-home"}`
		}
		if r.URL.Query().Get("check_out") != "2027-03-01" {
			t.Fatalf("wrong paid dates %s", r.URL)
		}
		return `{"home_slug":"a-home","start_date":"2027-02-01","end_date":"2027-03-01","available":true,"currency":"USD","charge_schedule":{"total_cost":660}}`
	})
	opts := RentalDetailOptions{CheckIn: "2027-02-01", CheckOut: "2027-03-01", RequestedCheckOut: "2027-02-23"}
	facts, err := RentalListingDetailsForStay(context.Background(), ref, opts)
	period := rentalMap(facts["checked_stay"])
	if err != nil || reads != 2 || period["requested_check_out"] != "2027-02-23" || period["rental_check_out"] != "2027-03-01" {
		t.Fatalf("lost paid or requested dates: %v %+v", err, facts)
	}
	for _, bad := range []string{"2027-03-02", "2027-02-22", "bad-date"} {
		opts.RequestedCheckOut = bad
		if _, err := RentalListingDetailsForStay(context.Background(), ref, opts); err == nil || reads != 2 {
			t.Fatalf("accepted invalid comparison %s, %v (%d reads)", bad, err, reads)
		}
	}
}
