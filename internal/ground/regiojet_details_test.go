package ground

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/sources"
	"golang.org/x/time/rate"
)

func TestRegioJetDetailsRefreshOriginalRoutePricesSeatsAndTerms(t *testing.T) {
	var current map[string]any
	if err := json.Unmarshal([]byte(loadGroundFixture(t, "regiojet_route_detail_2026-12-12.json")), &current); err != nil {
		t.Fatal(err)
	}
	// A later response can change independently of the original search.
	current["priceFrom"] = 11.2
	current["freeSeatsCount"], current["bookable"] = 0, false
	current["surcharge"] = map[string]any{"price": 2.5, "notification": "Mandatory surcharge"}
	class := current["priceClasses"].([]any)[0].(map[string]any)
	class["price"], class["freeSeatsCount"], class["bookable"] = 11.2, 0, false
	for _, value := range current["priceClasses"].([]any) {
		c := value.(map[string]any)
		c["freeSeatsCount"], c["bookable"] = 0, false
	}
	searches, details := 0, 0
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/restapi/routes/search/simple":
			searches++
			if r.Header.Get("X-Currency") != "EUR" || r.URL.Query().Get("currency") != "EUR" || len(r.URL.Query()["tariffs"]) != 1 || r.URL.Query().Get("tariffs") != "REGULAR" || r.URL.Query().Has("priceMax") {
				t.Errorf("unsupported display currency or different party sent to source: %s %+v", r.URL, r.Header)
			}
			_, _ = w.Write([]byte(loadGroundFixture(t, "regiojet_search_detail_reference.json")))
		case "/restapi/consts/locations":
			_, _ = w.Write([]byte(`[{"country":"Czechia","cities":[{"id":10202003,"name":"Prague"},{"id":10202002,"name":"Brno"}]}]`))
		case "/restapi/routes/8898869778/simple":
			details++
			q := r.URL.Query()
			if len(q) != 3 || q.Get("fromStationId") != "372825000" || q.Get("toStationId") != "3088864001" || q.Get("tariffs") != "REGULAR" || r.Header.Get("X-Currency") != "EUR" {
				t.Errorf("altered native route/segment/party/currency: %s %+v", r.URL, r.Header)
			}
			_ = json.NewEncoder(w).Encode(current)
		default:
			t.Errorf("unexpected route re-search/detail endpoint %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer stub.Close()
	oldClient, oldLimiter := httpClient, regiojetLimiter
	t.Cleanup(func() { httpClient, regiojetLimiter = oldClient, oldLimiter })
	httpClient = &http.Client{Transport: &redirectTransport{target: stub.URL}}
	regiojetLimiter = rate.NewLimiter(rate.Inf, 1)
	regiojetLocationCacheMu.Lock()
	oldLocations := regiojetLocationCache
	regiojetLocationCache = nil
	regiojetLocationCacheMu.Unlock()
	t.Cleanup(func() {
		regiojetLocationCacheMu.Lock()
		regiojetLocationCache = oldLocations
		regiojetLocationCacheMu.Unlock()
	})
	rows, err := SearchRegioJet(context.Background(), 10202003, 10202002, "2026-12-12", SearchOptions{Currency: "USD", MaxPrice: 15, Adults: 3})
	if err != nil || len(rows) != 1 || len(rows[0].SourceRefs) != 1 || rows[0].Currency != "EUR" || rows[0].Price != 10.5 {
		t.Fatalf("lost native reference or mislabeled currency: %+v err=%v", rows, err)
	}
	ref := rows[0].SourceRefs[0]
	out, err := TripDetails(context.Background(), ref)
	if err != nil || searches != 1 || details != 1 {
		t.Fatalf("detail lookup repeated broad search or failed: %v searches=%d details=%d", err, searches, details)
	}
	for _, flag := range []string{"schedule_checked", "fare_checked", "availability_checked", "ticket_conditions_checked"} {
		if out[flag] != true {
			t.Errorf("lost actual source verification %s: %+v", flag, out)
		}
	}
	if out["quote_total_verified"] != false || out["currency"] != "EUR" || out["scope"] != "route_segment" || out["pricing_party"].(map[string]any)["adults"] != 1 {
		t.Fatalf("claimed final total or requested three-person basis: %+v", out)
	}
	route := out["route"].(map[string]any)
	if route["priceFrom"] != 11.2 || route["freeSeatsCount"] != float64(0) || route["bookable"] != false || rows[0].Price != 10.5 {
		t.Fatalf("fresh details/snapshot or sold-out state were mixed: %+v", route)
	}
	priced := route["priceClasses"].([]any)[0].(map[string]any)
	if priced["creditPrice"] != 10.3 || priced["priceSource"] == "" || priced["conditions"] == nil || route["surcharge"].(map[string]any)["price"] != 2.5 {
		t.Fatalf("lost distinct credit fare, original terms, pricing ID or surcharge: %+v", route)
	}
	ctx, _ := sources.With(context.Background(), []string{"swiss_transport"})
	if _, err := TripDetails(ctx, ref); err == nil || searches != 1 || details != 1 {
		t.Fatal("out-of-scope route performed I/O")
	}
}

func TestRegioJetDetailsRejectChangedIdentityAndQuoteBasis(t *testing.T) {
	ref, _ := regioJetRouteRef(regiojetSearchResult{ID: "8898869778", DepartureStationID: 372825000, ArrivalStationID: 3088864001}, "CZK")
	var payload map[string]any
	status, requests := http.StatusOK, 0
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Header.Get("X-Currency") != "CZK" {
			t.Errorf("lost original quote currency: %+v", r.Header)
		}
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(payload)
	}))
	defer stub.Close()
	oldClient, oldLimiter := httpClient, regiojetLimiter
	t.Cleanup(func() { httpClient, regiojetLimiter = oldClient, oldLimiter })
	httpClient = &http.Client{Transport: &redirectTransport{target: stub.URL}}
	regiojetLimiter = rate.NewLimiter(rate.Inf, 1)
	for _, change := range []func(map[string]any){
		func(p map[string]any) { p["id"] = "8898869779" },
		func(p map[string]any) { p["departureStationId"] = 123 },
		func(p map[string]any) { p["arrivalStationId"] = 456 },
		func(p map[string]any) { p["currency"] = "EUR" },
		func(p map[string]any) {
			p["priceClasses"] = []any{map[string]any{"price": 100, "tariffs": []string{"CHILD"}}}
		},
		func(p map[string]any) {
			p["priceClasses"] = []any{map[string]any{"price": 200, "tariffs": []string{"REGULAR", "REGULAR"}}}
		},
	} {
		payload = map[string]any{"id": ref.ID, "departureStationId": 372825000, "arrivalStationId": 3088864001}
		change(payload)
		before := requests
		if _, err := TripDetails(context.Background(), ref); err == nil || requests != before+1 {
			t.Fatalf("accepted mismatching result or retried: %+v err=%v requests=%d", payload, err, requests)
		}
	}
	status = http.StatusForbidden
	before := requests
	if _, err := TripDetails(context.Background(), ref); err == nil || requests != before+1 {
		t.Fatal("access refusal was bypassed or retried")
	}
}

func TestRegioJetDetailsDoNotInventMissingQuoteFields(t *testing.T) {
	ref, _ := regioJetRouteRef(regiojetSearchResult{ID: "8898869778", DepartureStationID: 372825000, ArrivalStationID: 3088864001}, "EUR")
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"id":"8898869778","departureStationId":372825000,"arrivalStationId":3088864001,"departureTime":"2026-12-12T06:01:00.000+01:00","arrivalTime":"2026-12-12T08:40:00.000+01:00"}`))
	}))
	defer stub.Close()
	oldClient, oldLimiter := httpClient, regiojetLimiter
	t.Cleanup(func() { httpClient, regiojetLimiter = oldClient, oldLimiter })
	httpClient = &http.Client{Transport: &redirectTransport{target: stub.URL}}
	regiojetLimiter = rate.NewLimiter(rate.Inf, 1)
	out, err := TripDetails(context.Background(), ref)
	if err != nil || out["schedule_checked"] != true || out["fare_checked"] != false || out["availability_checked"] != false || out["ticket_conditions_checked"] != false {
		t.Fatalf("missing fields were reported as checked: %+v %v", out, err)
	}
}
