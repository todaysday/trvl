package ground

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
	"golang.org/x/time/rate"
)

func TestTransitousTripDetailsUseOriginalIDAndRetainScheduleFacts(t *testing.T) {
	id := "20261212_05:37_de-DELFI_3509103732"
	ref := models.SourceRef{Source: "transitous", Namespace: "motis_trip", Kind: "trip", ID: id}
	var requests int
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Path != "/api/v1/trip" || r.URL.Query().Get("tripId") != id || r.URL.Query().Get("detailedLegs") != "false" {
			t.Errorf("unexpected broad or altered request: %s", r.URL)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"legs": []any{map[string]any{
			"tripId": id, "cancelled": false, "realTime": true, "intermediateStops": []any{map[string]any{"name": "Ludwigslust", "departure": "2026-12-12T10:00:00Z"}},
		}}})
	}))
	defer stub.Close()
	oldClient, oldLimiter := transitousClient, transitousLimiter
	t.Cleanup(func() { transitousClient, transitousLimiter = oldClient, oldLimiter })
	transitousClient = &http.Client{Transport: &redirectTransport{target: stub.URL}}
	transitousLimiter = rate.NewLimiter(rate.Inf, 1)
	out, err := TripDetails(context.Background(), ref)
	if err != nil || requests != 1 || out["schedule_checked"] != true || out["availability_checked"] != false || out["fare_checked"] != false || out["scope"] != "vehicle_trip" {
		t.Fatalf("wrong detail semantics: %#v requests=%d err=%v", out, requests, err)
	}
	legs := out["itinerary"].(map[string]any)["legs"].([]any)
	leg := legs[0].(map[string]any)
	if leg["cancelled"] != false || leg["realTime"] != true || len(leg["intermediateStops"].([]any)) != 1 {
		t.Fatalf("lost original details: %#v", leg)
	}
	ctx, _ := sources.With(context.Background(), []string{"12go"})
	if _, err := TripDetails(ctx, ref); err == nil || requests != 1 {
		t.Fatal("out-of-scope detail performed I/O")
	}
	ref.Namespace = "some_other_id"
	if _, err := TripDetails(context.Background(), ref); err == nil || requests != 1 {
		t.Fatal("opaque unsupported ID was interpreted as MOTIS")
	}
}

func TestTransitousTripDetailsRejectDifferentTrip(t *testing.T) {
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"legs":[{"tripId":"different"}]}`))
	}))
	defer stub.Close()
	oldClient, oldLimiter := transitousClient, transitousLimiter
	t.Cleanup(func() { transitousClient, transitousLimiter = oldClient, oldLimiter })
	transitousClient = &http.Client{Transport: &redirectTransport{target: stub.URL}}
	transitousLimiter = rate.NewLimiter(rate.Inf, 1)
	if _, err := TripDetails(context.Background(), models.SourceRef{Source: "transitous", Namespace: "motis_trip", Kind: "trip", ID: "wanted"}); err == nil {
		t.Fatal("accepted a different trip")
	}
}

func TestTransitousSearchPreservesUniqueTripReferences(t *testing.T) {
	body := `{"itineraries":[{"legs":[{"mode":"WALK"},{"mode":"RAIL","tripId":"original-1"},{"mode":"RAIL","tripId":"original-1"},{"mode":"RAIL","tripId":"original-2"}]}]}`
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }))
	defer stub.Close()
	oldClient, oldLimiter := transitousClient, transitousLimiter
	t.Cleanup(func() { transitousClient, transitousLimiter = oldClient, oldLimiter })
	transitousClient = &http.Client{Transport: &redirectTransport{target: stub.URL}}
	transitousLimiter = rate.NewLimiter(rate.Inf, 1)
	rows, err := SearchTransitous(context.Background(), 52.5, 13.3, 53.5, 10.0, "2027-01-03")
	if err != nil || len(rows) != 1 || len(rows[0].SourceRefs) != 2 {
		t.Fatalf("lost or duplicated original IDs: %+v %v", rows, err)
	}
	for _, ref := range rows[0].SourceRefs {
		if !DetailSupported(ref) {
			t.Fatalf("search emitted unusable ref: %+v", ref)
		}
	}
}
