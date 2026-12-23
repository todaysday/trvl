package mcp

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestSearchCarsToolSchema(t *testing.T) {
	t.Parallel()

	tool := searchCarsTool()
	if tool.Name != "search_cars" {
		t.Fatalf("tool name = %q, want search_cars", tool.Name)
	}
	if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
		t.Fatalf("search_cars should be annotated read-only: %#v", tool.Annotations)
	}
	for _, prop := range []string{"pickup_location", "pickup_date", "dropoff_date", "currency", "passengers"} {
		if _, ok := tool.InputSchema.Properties[prop]; !ok {
			t.Fatalf("missing schema property %q", prop)
		}
	}
}

func TestHandleSearchCars_NoProviderGivesSensibleStatus(t *testing.T) {
	t.Setenv("SKYSCANNER_API_KEY", "")

	_, structured, err := handleSearchCars(context.Background(), map[string]any{
		"pickup_location": "Helsinki Airport",
		"pickup_date":     futureDateAfter(30),
		"dropoff_date":    futureDateAfter(33),
	}, nil, nil, nil)
	if err != nil {
		t.Fatalf("handleSearchCars returned error: %v", err)
	}
	result, ok := structured.(*models.CarSearchResult)
	if !ok {
		t.Fatalf("structured = %T, want *models.CarSearchResult", structured)
	}
	if result.Success || result.Count != 0 {
		t.Fatalf("success/count = %v/%d, want false/0", result.Success, result.Count)
	}
	if len(result.ProviderStatuses) != 1 || result.ProviderStatuses[0].FixHintCode != "MISSING_CREDENTIAL" {
		t.Fatalf("provider statuses = %#v", result.ProviderStatuses)
	}
}

func TestTravelRouterCarsIntent(t *testing.T) {
	t.Parallel()

	s := NewServer()
	target, intent := s.resolveTravelTarget("rental cars", "", "")
	if target != "search_cars" || intent != "cars" {
		t.Fatalf("resolved to %q/%q, want search_cars/cars", target, intent)
	}
	target, _ = s.resolveTravelTarget("search_cars", "", "")
	if target != "search_cars" {
		t.Fatalf("exact search_cars resolved to %q", target)
	}
}

func TestCarSourcesDirectAndTravel(t *testing.T) {
	t.Setenv("SKYSCANNER_API_KEY", "")
	s := NewServer()
	if s.toolDefs["search_cars"].InputSchema.Properties["sources"].Type != "array" {
		t.Fatal("car search must advertise sources")
	}
	for _, tc := range []struct {
		tool         string
		outer, inner any
		provider     any
		fail         bool
	}{
		{"search_cars", nil, []any{"SKYSCANNER", "trvl.skyscanner"}, nil, false},
		{"search_cars", nil, nil, "skyscanner", false},
		{"search_cars", nil, []string{"all"}, "skyscanner", false},
		{"travel", []string{"trvl.skyscanner"}, []string{"all"}, "SKYSCANNER", false},
		{"travel", nil, []any{"skyscanner"}, nil, false},
		{"travel", []string{"kiwi"}, nil, nil, true},
		{"travel", []string{"skyscanner"}, []any{"kiwi"}, nil, true},
		{"search_cars", nil, []any{"skyscanner", "db"}, nil, true},
		{"search_cars", nil, []any{"skyscanner"}, "kiwi", true},
		{"search_cars", nil, []any{"skyscanner"}, "skyscanner,kiwi", true},
		{"search_cars", nil, []any{"skyscanner"}, 42, true},
		{"search_cars", nil, "skyscanner", nil, true},
	} {
		params := map[string]any{"pickup_location": "HEL", "pickup_date": futureDateAfter(30), "dropoff_date": futureDateAfter(32)}
		if tc.inner != nil {
			params["sources"] = tc.inner
		}
		if tc.provider != nil {
			params["provider"] = tc.provider
		}
		args := params
		if tc.tool == "travel" {
			args = map[string]any{"intent": "search_cars", "params": params}
			if tc.outer != nil {
				args["sources"] = tc.outer
			}
		}
		_, payload, err := s.handlers[tc.tool](context.Background(), args, nil, nil, nil)
		if (err != nil) != tc.fail {
			t.Fatalf("%+v: err=%v", tc, err)
		}
		if tc.fail {
			continue
		}
		if tc.tool == "travel" {
			r := payload.(travelSmartResult)
			if r.DispatchedTo != "search_cars" || len(r.UnrecognizedParams) > 0 {
				t.Fatalf("car selection not recognized %+v", r)
			}
			payload = r.Result
		}
		// Search metadata can turn a typed result into a JSON object.
		data, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		var result models.CarSearchResult
		if err := json.Unmarshal(data, &result); err != nil {
			t.Fatal(err)
		}
		if len(result.ProviderStatuses) != 1 || result.ProviderStatuses[0].ID != "skyscanner" || result.ProviderStatuses[0].FixHintCode != "MISSING_CREDENTIAL" {
			t.Fatalf("unexpected provider status for %+v: %+v", tc, payload)
		}
	}
}

func TestRentalTermsInBothModes(t *testing.T) {
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	no, zero := false, 0.0
	first := models.CarOffer{Provider: "Agent", Supplier: "Rental", VehicleName: "City", Pickup: models.CarEndpoint{Location: "Vienna", Time: "10:30", Address: "North"}, Dropoff: models.CarEndpoint{Location: "Graz", Time: "14:00", Address: "South"}, Currency: "EUR", Price: 100, TaxesAndFees: &zero, FreeCancellation: &no, UnlimitedMileage: &no}
	second := first
	second.Price, second.Currency, second.TaxesAndFees, second.FreeCancellation, second.UnlimitedMileage = 130, "USD", nil, nil, nil
	result := models.CarSearchResult{Success: true, Count: 2, Offers: []models.CarOffer{first, second}}
	c := searchCapture{server: NewServer(), tool: "search_cars", category: searchCategory("search_cars"), compact: true}
	blocks, _, err := c.prepareSearchPages(result)
	if err != nil {
		t.Fatal(err)
	}
	rows := compactSectionRows(blocks[0].Text, "offers")
	if len(rows) != 2 {
		t.Fatalf("rates=%d", len(rows))
	}
	for key, value := range map[string]string{"pickup_address": "North", "pickup_time": "10:30", "dropoff_address": "South", "dropoff_time": "14:00", "currency": "EUR", "price": "100", "free_cancellation": "false", "unlimited_mileage": "false", "taxes_and_fees": "0"} {
		if rows[0][key] != value {
			t.Fatalf("%s=%q", key, rows[0][key])
		}
	}
	if rows[1]["currency"] != "USD" || rows[1]["price"] != "130" || rows[1]["free_cancellation"] != "" || rows[1]["unlimited_mileage"] != "" || rows[1]["taxes_and_fees"] != "" {
		t.Fatal("unknown terms lost")
	}
	c.compact = false
	_, raw, err := c.prepareSearchPages(result)
	if err != nil {
		t.Fatal(err)
	}
	var full models.CarSearchResult
	data, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(data, &full); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(full, result) {
		t.Fatal("changed full rental terms")
	}
}
