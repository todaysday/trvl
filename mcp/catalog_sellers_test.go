package mcp

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

func TestProvidersListAliasAndCategories(t *testing.T) {
	s := NewServer()
	if !reflect.DeepEqual(s.toolDefs["list_sources"].InputSchema, s.toolDefs["providers_list"].InputSchema) {
		t.Fatal("legacy discovery schema differs")
	}
	for _, tc := range []struct {
		category, provider, source string
		search                     []string
	}{
		{"hotels", "google", "google_hotels", []string{"search_accommodations", "search_hotels"}},
		{"flights", "google", "google_flights", []string{"search_flights", "search_dates"}},
		{"ground", "digitransit", "vr", []string{"search_ground"}},
		{"cars", "skyscanner", "skyscanner", []string{"search_cars"}},
	} {
		params := map[string]any{"category": tc.category, "provider": tc.provider}
		current := travelCatalog(t, s, "providers_list", params, tc.provider)
		legacy := travelCatalog(t, s, "list_sources", params, tc.provider)
		if !reflect.DeepEqual(current, legacy) || len(current.Sources) != 1 || current.Sources[0].ID != tc.source || !slices.Equal(current.Sources[0].SearchTools, tc.search) {
			t.Fatalf("bad scoped discovery or compatibility for %s: %+v, %+v", tc.category, current, legacy)
		}
		if !strings.Contains(current.Note, "observed_sellers") || !strings.Contains(current.Note, "list_providers") || !strings.Contains(current.Note, `sources=["`+tc.source+`"]`) {
			t.Fatalf("missing provider usage guidance in %s", current.Note)
		}
	}
}

func TestProvidersListSellersAndBookingSites(t *testing.T) {
	s := NewServer()
	// One acquisition ID spans multiple categories with independent lists.
	rows := travelCatalog(t, s, "providers_list", map[string]any{"provider": "pricewin"}).Sources
	if len(rows) != 2 {
		t.Fatalf("expected hotels and flights: %+v", rows)
	}
	want := map[sources.Category][]string{
		sources.Hotels:  {"Agoda", "Airbnb", "Booking.com", "Expedia", "Hotels.com", "OpenTravel", "Priceline", "Traveloka", "Trip.com", "official"},
		sources.Flights: {"Agoda", "Booking.com", "Google Flights", "Kiwi.com", "Mytour.vn", "Traveloka", "Trip.com", "Vietravel Airlines"},
	}
	for _, row := range rows {
		if row.ID != "pricewin" || row.SellersComplete || row.SellerScope != "partial" || !slices.Equal(row.Sellers, want[row.Category]) || row.SellerParameter != "" {
			t.Errorf("wrong PriceWin roster: %+v", row)
		}
	}
	for _, tc := range []struct{ category, id, scope, seller string }{
		{"hotels", "openbnb", "full", "Airbnb"},
		{"hotels", "hotelscombined", "partial", "Agoda.com"},
		{"hotels", "trivago", "partial", "Booking.com"},
		{"hotels", "hometogo", "partial", "Vrbo"},
		{"hotels", "google_hotels", "partial", "Expedia"},
		{"ground", "12go", "dynamic", ""},
		{"flights", "virail", "dynamic", ""},
		{"cars", "skyscanner", "dynamic", ""},
	} {
		rows := travelCatalog(t, s, "providers_list", map[string]any{"category": tc.category, "provider": tc.id}).Sources
		if len(rows) != 1 || rows[0].SellerScope != tc.scope || tc.seller != "" && !slices.Contains(rows[0].Sellers, tc.seller) || tc.scope == "dynamic" && rows[0].SellersComplete {
			t.Errorf("unexpected roster for %s: %+v", tc.id, rows)
			continue
		}
		if tc.id == "hotelscombined" && rows[0].SellerParameter != "hotelscombined_sites" {
			t.Fatal("site restriction missing")
		}
	}
}

func TestPriceWinObservedSellersRemainIndependent(t *testing.T) {
	observed := collectSearchSellers([]models.PriceSource{
		{Provider: "pricewin", Seller: "priceline"},
		{Provider: "pricewin", Seller: "Other partner"},
	})
	if !slices.Equal(observed["pricewin"], []string{"Other partner", "priceline"}) {
		t.Fatalf("observed sellers must come from the offers and retain provider spelling: %v", observed)
	}
}

func TestOpenBNBChildCountInFilterCatalog(t *testing.T) {
	s := NewServer()
	filters := travelCatalog(t, s, "list_filters", map[string]any{"provider": "openbnb"})
	if !slices.Contains(filters.BySource["openbnb"], "children_ages") || !strings.Contains(filters.Note, "count children") {
		t.Fatalf("missing count-only occupancy guidance: %+v %s", filters.BySource, filters.Note)
	}
	other := travelCatalog(t, s, "list_filters", map[string]any{"provider": "google_hotels"})
	if strings.Contains(other.Note, "OpenBNB") {
		t.Fatalf("irrelevant occupancy guidance: %s", other.Note)
	}
}

func TestProvidersListCarsConfigurationAndFilters(t *testing.T) {
	s := NewServer()
	for _, tc := range []struct{ setting, status string }{{"", "requires_key"}, {"local-test-setting", "configured"}} {
		t.Setenv("SKYSCANNER_API_KEY", tc.setting)
		rows := travelCatalog(t, s, "providers_list", map[string]any{"category": "cars"}).Sources
		if len(rows) != 1 || rows[0].ID != "skyscanner" || rows[0].Kind != "aggregator" || rows[0].Configuration != tc.status {
			t.Errorf("incorrect local configuration: %+v", rows)
		}
	}
	data := travelCatalog(t, s, "list_filters", map[string]any{"category": "cars"})
	if data.Tool != "search_cars" || !slices.Equal(data.BySource["skyscanner"], []string{"driver_age", "dropoff_date", "dropoff_location", "dropoff_time", "passengers", "pickup_date", "pickup_location", "pickup_time"}) {
		t.Fatalf("upstream car fields: %s %v", data.Tool, data.BySource)
	}
}

func TestProvidersListNoSearchAndReplyBudget(t *testing.T) {
	s := NewServer()
	for _, name := range []string{"search_hotels", "search_accommodations", "search_flights", "search_ground", "search_cars", "list_providers"} {
		s.handlers[name] = nil
	}
	for _, name := range []string{"providers_list", "list_sources", "travel"} {
		args := map[string]any{"check_in": "2027-02-01", "check_out": "2027-02-23"}
		if name == "travel" {
			args = map[string]any{"intent": "providers_list", "params": args}
		}
		resp := s.HandleRequest(jsonRequest(t, "tools/call", 1, map[string]any{"name": name, "arguments": args}))
		if resp == nil || resp.Error != nil {
			t.Fatalf("%s failed: %+v", name, resp)
		}
		result, ok := resp.Result.(ToolCallResult)
		if !ok || result.IsError {
			t.Fatalf("%s rejected discovery: %+v", name, resp.Result)
		}
		raw, err := json.Marshal(result)
		if err != nil || len(raw) >= replyBudget {
			t.Fatalf("%s reply %d bytes, %v", name, len(raw), err)
		}
		t.Logf("%s catalogue %d bytes", name, len(raw))
	}
}

func TestProvidersListStaticContract(t *testing.T) {
	s := NewServer()
	def := s.toolDefs["providers_list"]
	if !strings.Contains(def.Description, "observed_sellers") {
		t.Fatal("catalogue must explain where to find actual sellers")
	}
	want := []string{"category", "provider", "sources", "check_in", "check_out"}
	if len(def.InputSchema.Properties) != len(want) {
		t.Fatalf("unexpected inputs: %+v", def.InputSchema.Properties)
	}
	for _, key := range want {
		if _, ok := def.InputSchema.Properties[key]; !ok {
			t.Errorf("missing parameter %s", key)
		}
	}
	if _, _, failed := callTool(t, s, "providers_list", map[string]any{"category": "ground", "provider": "skyscanner"}); !failed {
		t.Fatal("a rental car source must not match ground searches")
	}
}
