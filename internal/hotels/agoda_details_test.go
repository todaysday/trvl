package hotels

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

func TestAgodaOriginalPropertyDetailsSingleRequest(t *testing.T) {
	fixture, err := os.ReadFile("testdata/agoda_property_details.json")
	if err != nil {
		t.Fatal(err)
	}
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		vars, _ := body["variables"].(map[string]any)
		property, _ := vars["PropertyDetailsRequest"].(map[string]any)
		if r.URL.Path != "/graphql/search" || body["operationName"] != "propertyDetailsSearch" || !reflect.DeepEqual(property["propertyIds"], []any{float64(86662172)}) {
			t.Errorf("point lookup changed identity or repeated search: %+v", body)
		}
		if vars["CitySearchRequest"] != nil || r.Header.Get("Cookie") != "" || r.Header.Get("x-gate-meta") != "" {
			t.Error("static public lookup added unrelated search or credential state")
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(fixture)
	}))
	defer server.Close()
	base := agodaBaseURL
	agodaBaseURL = server.URL
	t.Cleanup(func() { agodaBaseURL = base })
	result, err := AgodaPropertyDetails(context.Background(), models.SourceRef{Source: "agoda", ID: "86662172"})
	if err != nil || calls != 1 || result["property_id"] != "86662172" || result["pricing_checked"] != false || result["availability_checked"] != false || result["dates_checked"] != false {
		t.Fatalf("details: calls=%d result=%+v err=%v", calls, result, err)
	}
	property := result["property"].(map[string]any)
	photos := result["photos"].(map[string]any)["hotelImages"].([]any)
	scores := result["review_scores"].(map[string]any)["providerReviewScore"].([]any)
	if property["displayName"] != "The Hoxton, Berlin" || len(photos) != 57 || len(scores) != 3 {
		t.Fatalf("lost static source sections: property=%v photos=%d review_sources=%d", property["displayName"], len(photos), len(scores))
	}
}

func TestAgodaPointDetailsIdentityErrorsAndSourceScope(t *testing.T) {
	for _, body := range []string{
		`{"data":{"propertyDetailsSearch":{"propertyDetails":[]}}}`,
		`{"data":{"propertyDetailsSearch":{"propertyDetails":[{"propertyId":2,"contentDetail":{"propertyId":2}}]}}}`,
		`{"data":{"propertyDetailsSearch":{"propertyDetails":[{"propertyId":1,"contentDetail":{"propertyId":2}}]}}}`,
		`{"data":{"propertyDetailsSearch":{"propertyDetails":[{"propertyId":1,"contentDetail":{"propertyId":1,"contentSummary":{"propertyId":2}}}]}}}`,
		`{"errors":[{"message":"missing required request"}]}`,
	} {
		if _, err := parseAgodaPropertyDetails([]byte(body), 1); err == nil {
			t.Errorf("accepted missing or mismatched property: %s", body)
		}
	}
	for _, ref := range []models.SourceRef{
		{Source: "trivago", ID: "1"}, {Source: "agoda", Namespace: "booking", ID: "1"},
		{Source: "agoda", Kind: "rate", ID: "1"}, {Source: "agoda", ID: "01"}, {Source: "agoda", ID: "hotel-1"},
		{Source: "agoda", URL: "https://www.agoda.com/property/hotel/city.html"},
	} {
		if AgodaDetailSupported(ref) {
			t.Errorf("accepted non-original property ID: %+v", ref)
		}
	}
	ctx, _ := sources.With(context.Background(), []string{"booking"})
	if _, err := AgodaPropertyDetails(ctx, models.SourceRef{Source: "agoda", ID: "1"}); err == nil {
		t.Fatal("ignored source scope")
	}
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
	}))
	defer server.Close()
	base := agodaBaseURL
	agodaBaseURL = server.URL
	t.Cleanup(func() { agodaBaseURL = base })
	if _, err := AgodaPropertyDetails(context.Background(), models.SourceRef{Source: "agoda", ID: "1"}); err == nil || calls != 1 {
		t.Fatal(fmt.Sprintf("failure must not trigger searches or retry cascades: calls=%d err=%v", calls, err))
	}
}
