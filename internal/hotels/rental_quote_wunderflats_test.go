package hotels

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func wunderflatsEstimateFixture(t *testing.T) map[string]any {
	return rentalTestJSON(t, `{"_id":"65cc89b38649b460f6427ec2","partOfGroup":false,"price":175000,"deposit":280000,"currency":"EUR","fee":10,"sftValue":24900,"finalCleaningFee":30900,"pricing":{"fixedTerm":{"rent":175000,"deposit":280000,"finalCleaningFee":30900,"monthlyPrices":null},"openEnded":{"totalRent":null}}}`)
}

func wunderflatsEstimateHTML(t *testing.T, listing map[string]any) []byte {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"pageData": map[string]any{"listing": listing}})
	if err != nil {
		t.Fatal(err)
	}
	return []byte(`<script id="data-hydrant">` + string(raw) + `</script>`)
}

func TestRentalWunderflatsUsesSourceFullScheduleWithoutClaimingQuote(t *testing.T) {
	ref := models.SourceRef{Source: "wunderflats", ID: "65cc89b38649b460f6427ec2", URL: "https://wunderflats.com/en/furnished-apartment/x/65cc89b38649b460f6427ec2"}
	requests := 0
	rentalMockHTTP(t, func(r *http.Request) string {
		requests++
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		variables := rentalPath(payload, "variables")
		if r.URL.Host != "wunderflats.com" || r.URL.Path != "/api/nexus" || r.Method != http.MethodPost || !strings.HasPrefix(rentalText(payload["query"]), "query costSummary(") ||
			variables["from"] != "2027-03-01" || variables["to"] != "2027-05-31" || variables["price"] != float64(175000) || variables["deposit"] != float64(280000) || r.Header.Get("Authorization") != "" {
			t.Fatalf("unexpected cost calculator request: %s %+v", r.URL, payload)
		}
		return `{"data":{"costSummary":{"instalment":455000,"months":[{"month":"2027-03","price":175000},{"month":"2027-04","price":175000},{"month":"2027-05","price":175000}],"deposit":280000,"rent":175000}}}`
	})
	facts := map[string]any{}
	opts := RentalDetailOptions{CheckIn: "2027-03-01", CheckOut: "2027-06-01", Adults: 1, Rooms: 1}
	if err := rentalWunderflatsQuote(context.Background(), facts, ref, wunderflatsEstimateHTML(t, wunderflatsEstimateFixture(t)), opts); err != nil || requests != 1 {
		t.Fatalf("fixed-period source calculator failed: %+v %v requests=%d", facts, err, requests)
	}
	stay := rentalMap(facts["stay_quote"])
	if stay["source_rent_total"] != float64(5250) || stay["known_cost_total"] != float64(5808) || stay["total_price"] != nil || stay["nightly_price"] != nil || facts["stay_price_verified"] != false || facts["quote_status"] != "estimate" ||
		rentalMap(facts["security_deposit"])["amount"] != float64(2800) || rentalPath(stay, "price_components")["tenant_fee"] != float64(249) {
		t.Fatalf("wrong fee/unit or source calculator promoted to a quote: %+v", facts)
	}
}

func TestRentalWunderflatsKeepsGroupSeasonalAndOpenEndedUnsupported(t *testing.T) {
	ref := models.SourceRef{Source: "wunderflats", ID: "65cc89b38649b460f6427ec2", URL: "https://wunderflats.com/en/furnished-apartment/x/65cc89b38649b460f6427ec2"}
	rentalMockHTTP(t, func(r *http.Request) string {
		t.Fatalf("unsupported property fetched a calculator: %s", r.URL)
		return ""
	})
	for _, tc := range []struct {
		name string
		edit func(map[string]any)
	}{
		{"group", func(l map[string]any) { l["partOfGroup"] = true }},
		{"legacy seasonal", func(l map[string]any) {
			l["monthlyPrices"] = []any{map[string]any{"month": float64(3), "price": float64(190000)}}
		}},
		{"legacy mixed contract", func(l map[string]any) { l["rentalOption"] = "BOTH" }},
		{"seasonal", func(l map[string]any) {
			rentalPath(l, "pricing", "fixedTerm")["monthlyPrices"] = map[string]any{"03": float64(190000)}
		}},
		{"open ended", func(l map[string]any) { l["isUnlimited"] = true }},
		{"mixed contract", func(l map[string]any) { rentalPath(l, "pricing", "openEnded")["totalRent"] = float64(160000) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			listing := wunderflatsEstimateFixture(t)
			tc.edit(listing)
			facts := map[string]any{}
			opts := RentalDetailOptions{CheckIn: "2027-03-01", CheckOut: "2027-06-01", Adults: 1, Rooms: 1}
			rentalRequestedStay(facts, opts, opts.CheckOut)
			if err := rentalWunderflatsQuote(context.Background(), facts, ref, wunderflatsEstimateHTML(t, listing), opts); err != nil || facts["quote_status"] != "unsupported" || facts["quote_notice"] == nil || facts["stay_quote"] != nil || facts["stay_price_verified"] != false {
				t.Fatalf("ambiguous rental produced an estimate: %+v err=%v", facts, err)
			}
		})
	}
	listing := wunderflatsEstimateFixture(t)
	listing["_id"] = "another-listing"
	if err := rentalWunderflatsQuote(context.Background(), map[string]any{}, ref, wunderflatsEstimateHTML(t, listing), RentalDetailOptions{CheckIn: "2027-03-01", CheckOut: "2027-06-01"}); err == nil {
		t.Fatal("accepted another property identity")
	}
}

func TestRentalWunderflatsRejectsIncompleteOrInconsistentSchedules(t *testing.T) {
	opts := RentalDetailOptions{CheckIn: "2027-03-20", CheckOut: "2027-05-21", Adults: 1, Rooms: 1}
	base := `{"rent":175000,"deposit":280000,"months":[{"month":"2027-03","price":67742},{"month":"2027-04","price":175000},{"month":"2027-05","price":112903}]}`
	for _, tc := range []struct {
		name string
		edit func(map[string]any)
	}{
		{"mismatched rent", func(q map[string]any) { q["rent"] = float64(180000) }},
		{"mismatched deposit", func(q map[string]any) { q["deposit"] = float64(270000) }},
		{"missing month", func(q map[string]any) { q["months"] = q["months"].([]any)[:2] }},
		{"duplicate month", func(q map[string]any) { rentalMap(q["months"].([]any)[1])["month"] = "2027-03" }},
		{"fractional amount", func(q map[string]any) { rentalMap(q["months"].([]any)[0])["price"] = 67742.5 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			quote := rentalTestJSON(t, base)
			tc.edit(quote)
			facts := map[string]any{}
			if err := applyWunderflatsEstimate(facts, quote, wunderflatsEstimateFixture(t), opts); err == nil || facts["stay_quote"] != nil {
				t.Fatalf("inconsistent calculator response accepted: %+v err=%v", facts, err)
			}
		})
	}
	listing := wunderflatsEstimateFixture(t)
	delete(listing, "sftValue")
	facts := map[string]any{}
	if err := applyWunderflatsEstimate(facts, rentalTestJSON(t, base), listing, opts); err != nil || rentalMap(facts["stay_quote"])["known_cost_total"] != 3865.45 || rentalMap(facts["stay_quote"])["published_mandatory_costs_known"] != false || rentalPath(facts, "stay_quote", "price_components")["tenant_fee"] != nil {
		t.Fatalf("unknown tenant fee became zero or monthly multiplication replaced schedule: %+v err=%v", facts, err)
	}
}

func TestRentalWunderflatsDepositRetainsPublicUnitWithOrWithoutQuote(t *testing.T) {
	ref := models.SourceRef{Source: "wunderflats", ID: "65cc89b38649b460f6427ec2", URL: "https://wunderflats.com/en/furnished-apartment/x/65cc89b38649b460f6427ec2"}
	listing := wunderflatsEstimateFixture(t)
	facts := map[string]any{}
	opts := RentalDetailOptions{CheckIn: "2027-03-01", CheckOut: "2027-04-01", Adults: 2, Rooms: 1}
	if err := rentalWunderflatsTerms(facts, ref, wunderflatsEstimateHTML(t, listing), opts); err != nil {
		t.Fatal(err)
	}
	check := func() {
		t.Helper()
		dep := rentalMap(facts["security_deposit"])
		if dep["amount"] != 2800.0 || dep["amount_unit"] != "major_currency_unit" || dep["currency"] != "EUR" || facts["amount_unit"] != nil || rentalMap(facts["lease_terms"])["amount_unit"] != "minor_currency_unit" || rentalMap(facts["lease_terms"])["deposit"] != 280000.0 {
			t.Fatalf("ambiguous security deposit units: %+v", facts)
		}
	}
	check()
	if err := applyWunderflatsEstimate(facts, rentalTestJSON(t, `{"rent":175000,"deposit":280000,"months":[{"month":"2027-03","price":175000}]}`), listing, opts); err != nil {
		t.Fatal(err)
	}
	check()
	listing["deposit"] = -1.0
	invalid := map[string]any{}
	if err := rentalWunderflatsTerms(invalid, ref, wunderflatsEstimateHTML(t, listing), opts); err != nil || invalid["security_deposit"] != nil {
		t.Fatalf("invalid deposit promoted to valid amount: %+v, %v", invalid, err)
	}
}
