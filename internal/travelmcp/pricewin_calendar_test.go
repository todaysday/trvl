package travelmcp

import (
	"context"
	"reflect"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

func TestPriceWinCalendarReadsEachMonthOnceAndPreservesCurrency(t *testing.T) {
	var months []string
	fixtureSource(t, "pricewin", map[string]func(map[string]any) any{
		"get_flight_fare_calendar": func(args map[string]any) any {
			month, _ := args["month"].(string)
			months = append(months, month)
			if args["origin"] != "MNL" || args["destination"] != "CEB" || args["cabin"] != "business" || len(args) != 4 {
				t.Errorf("wrong request or unsupported currency/party: %#v", args)
			}
			date, currency := "2027-02-25", "USD"
			if month == "2027-03" {
				date, currency = "2027-03-02", "EUR"
			}
			return map[string]any{"origin": "MNL", "destination": "CEB", "month": month, "cabin": "business", "currency": currency,
				"days":        []any{map[string]any{"date": date, "price": 100, "source": "Google Flights", "observedAt": "2026-12-10T01:00:00Z"}, map[string]any{"date": month + "-01", "price": nil}},
				"retrievedAt": "2026-12-11T01:00:00Z"}
		},
	})
	rows, status := PriceWinFareCalendar(context.Background(), FlightCalendarRequest{
		Origin: "MNL", Destination: "CEB", FromDate: "2027-02-20", ToDate: "2027-03-05", Cabin: "business",
	})
	if !reflect.DeepEqual(months, []string{"2027-02", "2027-03"}) || status.Status != models.StatusOK || len(rows) != 2 {
		t.Fatalf("months=%v status=%+v rows=%+v", months, status, rows)
	}
	if rows[1].Currency != "EUR" || rows[0].ObservedAt == "" || rows[0].ObservedSource != "Google Flights" || rows[0].Source != "pricewin" || rows[0].PriceBasis != "one_way_per_adult" || rows[0].DataKind != "stored_observation" {
		t.Fatalf("stored quote lost its original meaning: %+v", rows)
	}
}

func TestPriceWinCalendarRejectsMisidentifiedOrUnpricedCurrency(t *testing.T) {
	req := FlightCalendarRequest{Origin: "MNL", Destination: "CEB", FromDate: "2027-02-01", ToDate: "2027-02-28"}
	base := func() map[string]any {
		return map[string]any{"origin": "MNL", "destination": "CEB", "month": "2027-02", "cabin": "economy", "currency": "USD", "days": []any{map[string]any{"date": "2027-02-02", "price": 50}}}
	}
	for _, mutate := range []func(map[string]any){
		func(m map[string]any) { m["destination"] = "DVO" },
		func(m map[string]any) { delete(m, "currency") },
		func(m map[string]any) { m["days"] = []any{map[string]any{"date": "2027-03-02", "price": 50}} },
		func(m map[string]any) {
			m["days"] = []any{map[string]any{"date": "2027-02-02", "price": 50}, map[string]any{"date": "2027-02-02", "price": 40}}
		},
	} {
		body := base()
		mutate(body)
		if _, err := priceWinCalendarRows(body, req, "2027-02", "economy"); err == nil {
			t.Errorf("accepted invalid calendar: %#v", body)
		}
	}
	body := base()
	body["days"] = []any{map[string]any{"date": "2027-02-02", "price": nil}}
	if rows, err := priceWinCalendarRows(body, req, "2027-02", "economy"); err != nil || len(rows) != 0 {
		t.Fatalf("missing observation must remain absent: %v %v", rows, err)
	}
}

func TestPriceWinCalendarHonorsSelectionAndRangeBound(t *testing.T) {
	ctx, _ := sources.With(context.Background(), []string{"google_flights"})
	if _, s := PriceWinFareCalendar(ctx, FlightCalendarRequest{}); s.Status == models.StatusOK {
		t.Fatal("out-of-scope PriceWin succeeded")
	}
	_, s := PriceWinFareCalendar(context.Background(), FlightCalendarRequest{Origin: "MNL", Destination: "CEB", FromDate: "2027-01-01", ToDate: "2027-08-01"})
	if s.Status == models.StatusOK || s.Status == models.StatusNotConfigured {
		t.Fatalf("month budget should fail before connecting: %+v", s)
	}
}

func TestPriceWinInsightPreservesNullAndOriginalEnvelope(t *testing.T) {
	fixtureSource(t, "pricewin", map[string]func(map[string]any) any{
		"get_flight_price_insight": func(args map[string]any) any {
			if args["date"] != "2026-01-01" || args["cabin"] != "economy" || len(args) != 4 {
				t.Errorf("wrong insight request: %#v", args)
			}
			return map[string]any{"insight": nil, "observationTime": "not_provided_by_source"}
		},
	})
	result, err := PriceWinFlightInsight(context.Background(), "MNL", "CEB", "2026-01-01", "")
	if err != nil || result["insight"] != nil || result["live_price_verified"] != false || result["data_kind"] != "stored_observation" {
		t.Fatalf("history fabricated or rejected: %+v %v", result, err)
	}
	if result["source_result"].(map[string]any)["observationTime"] != "not_provided_by_source" {
		t.Fatal("lost source envelope")
	}
}
