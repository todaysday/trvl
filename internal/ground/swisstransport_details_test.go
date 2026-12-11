package ground

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
	"golang.org/x/time/rate"
)

// Fixtures are public, anonymous search/detail responses captured 2026-12-11.
// They preserve the native trip ID, service day and the complete vehicle run.
func TestSwissTransportDetailsFollowOriginalServiceDay(t *testing.T) {
	rows, err := parseSwissTransportConnections([]byte(loadGroundFixture(t, "swiss_transport_connections_detail_reference.json")), "Zurich", "Bern")
	if err != nil || len(rows) != 1 || len(rows[0].SourceRefs) != 1 {
		t.Fatalf("missing original trip reference: %+v %v", rows, err)
	}
	ref := rows[0].SourceRefs[0]
	if ref.ID != ".ojp-91-8-E.1.TA.1688.j26" || !DetailSupported(ref) {
		t.Fatalf("wrong native reference: %+v", ref)
	}
	// A priced twin may become the headline, but must not lose this source's
	// service-day context during merging or serialization to the detail cache.
	other := rows[0].Clone()
	other.Provider, other.Price, other.Currency, other.SourceRefs = "oebb", 25, "EUR", nil
	merged := models.ResolveGroundSources(append(rows, other))
	encoded, _ := json.Marshal(merged)
	var restored []models.GroundRoute
	if json.Unmarshal(encoded, &restored) != nil || len(restored) != 1 || len(restored[0].SourceRefs) != 1 || restored[0].SourceRefs[0] != ref {
		t.Fatalf("merge/cache lost original context: %s", encoded)
	}
	requests := 0
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		q := r.URL.Query()
		if r.URL.Path != "/v1/trip" || q.Get("id") != ref.ID || q.Get("date") != "2026-12-12" || len(q) != 2 {
			t.Errorf("not the original dated trip lookup: %s", r.URL)
		}
		_, _ = w.Write([]byte(loadGroundFixture(t, "swiss_transport_trip_2026-12-12.json")))
	}))
	defer stub.Close()
	oldClient, oldLimiter := swissTransportClient, swissTransportLimiter
	t.Cleanup(func() { swissTransportClient, swissTransportLimiter = oldClient, oldLimiter })
	swissTransportClient = &http.Client{Transport: &redirectTransport{target: stub.URL}}
	swissTransportLimiter = rate.NewLimiter(rate.Inf, 1)
	out, err := TripDetails(context.Background(), restored[0].SourceRefs[0])
	if err != nil || requests != 1 || out["schedule_checked"] != true || out["fare_checked"] != false || out["availability_checked"] != false {
		t.Fatalf("incorrect fresh timetable semantics: %+v err=%v calls=%d", out, err, requests)
	}
	journey := out["journey"].(map[string]any)
	if journey["cancelled"] != false || journey["capacity2nd"] != float64(1) || len(journey["passList"].([]any)) != 12 || out["scope"] != "vehicle_trip" {
		t.Fatalf("lost complete run/occupancy/cancellation data: %+v", out)
	}
	ctx, _ := sources.With(context.Background(), []string{"regiojet"})
	if _, err := TripDetails(ctx, ref); err == nil || requests != 1 {
		t.Fatal("out-of-scope trip performed I/O")
	}
}

func TestSwissTransportDetailsRejectWrongIdentityAndDay(t *testing.T) {
	ref, _ := swissTransportTripRef(swissTransportTrip{ID: "trip-1", Date: "2026-12-12"})
	var response string
	requests := 0
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++
		_, _ = w.Write([]byte(response))
	}))
	defer stub.Close()
	oldClient, oldLimiter := swissTransportClient, swissTransportLimiter
	t.Cleanup(func() { swissTransportClient, swissTransportLimiter = oldClient, oldLimiter })
	swissTransportClient = &http.Client{Transport: &redirectTransport{target: stub.URL}}
	swissTransportLimiter = rate.NewLimiter(rate.Inf, 1)
	for _, body := range []string{
		`{"trips":[{"trip":{"id":"other","date":"2026-12-12"},"cancelled":false}]}`,
		`{"trips":[{"trip":{"id":"trip-1","date":"2026-12-13"},"cancelled":false}]}`,
		`{"trips":[{"trip":{"id":"trip-1","date":"2026-12-12"}}]}`,
		`{"trips":[]}`, `{"trips":null}`, `not json`,
	} {
		response = body
		before := requests
		if _, err := TripDetails(context.Background(), ref); err == nil || requests != before+1 {
			t.Fatalf("accepted an unverified run, or retried a search: %s calls=%d err=%v", body, requests, err)
		}
	}
}

func TestGroundDetailReferencesRequireCompletePublicContext(t *testing.T) {
	requests := 0
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer stub.Close()
	oldSwiss, oldRegioJet := swissTransportClient, httpClient
	t.Cleanup(func() { swissTransportClient, httpClient = oldSwiss, oldRegioJet })
	client := &http.Client{Transport: &redirectTransport{target: stub.URL}}
	swissTransportClient, httpClient = client, client
	swiss, _ := swissTransportTripRef(swissTransportTrip{ID: "trip-1", Date: "2026-12-12"})
	rj, _ := regioJetRouteRef(regiojetSearchResult{ID: "8898869778,8898869779", DepartureStationID: 372825000, ArrivalStationID: 3088864001}, "EUR")
	if !DetailSupported(swiss) || !DetailSupported(rj) {
		t.Fatal("complete native references should be supported")
	}
	var invalid []models.SourceRef
	for _, original := range []models.SourceRef{swiss, rj} {
		for _, modify := range []func(*models.SourceRef){
			func(r *models.SourceRef) { r.URL = "" },
			func(r *models.SourceRef) { r.Namespace = "opaque" },
			func(r *models.SourceRef) { r.ID = "different" },
			func(r *models.SourceRef) { r.ID += "\n" },
			func(r *models.SourceRef) { r.Kind = "quote" },
			func(r *models.SourceRef) { r.URL += "&unrecognized=value" },
			func(r *models.SourceRef) { r.URL += "#fragment" },
			func(r *models.SourceRef) {
				u, _ := url.Parse(r.URL)
				u.Host = "example.org"
				r.URL = u.String()
			},
		} {
			copy := original
			modify(&copy)
			invalid = append(invalid, copy)
		}
	}
	for key, value := range map[string]string{"date": "2026-02-30", "id": "other"} {
		copy := swiss
		u, _ := url.Parse(copy.URL)
		q := u.Query()
		q.Set(key, value)
		u.RawQuery = q.Encode()
		copy.URL = u.String()
		invalid = append(invalid, copy)
	}
	for _, suffix := range []string{"&date=2026-12-13", "&id=trip-1"} {
		copy := swiss
		copy.URL += suffix
		invalid = append(invalid, copy)
	}
	for key, value := range map[string]string{"fromStationId": "0", "toStationId": "-1", "tariffs": "CHILD", "currency": "USD"} {
		copy := rj
		u, _ := url.Parse(copy.URL)
		q := u.Query()
		q.Set(key, value)
		u.RawQuery = q.Encode()
		copy.URL = u.String()
		invalid = append(invalid, copy)
	}
	for _, ref := range invalid {
		if DetailSupported(ref) {
			t.Errorf("accepted incomplete or altered context: %+v", ref)
		}
		if _, err := TripDetails(context.Background(), ref); err == nil {
			t.Errorf("invalid reference reached a lookup: %+v", ref)
		}
	}
	if requests != 0 {
		t.Fatalf("invalid references performed %d network requests", requests)
	}
}
