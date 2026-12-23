package mcp

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/sources"
)

type catalogPayload struct {
	Tool       string              `json:"tool"`
	Note       string              `json:"note"`
	Parameters InputSchema         `json:"parameters"`
	Sources    []catalogEntry      `json:"sources"`
	BySource   map[string][]string `json:"by_source"`
	Amenities  map[string][]string `json:"amenities"`
}

// Go through the compact public entry point so both scope wrappers, the
// actual smart router and the registered catalog handlers run together.
func travelCatalog(t *testing.T, s *Server, intent string, params map[string]any, outer ...string) catalogPayload {
	t.Helper()
	args := map[string]any{"intent": intent, "params": params}
	if outer != nil {
		args["sources"] = outer
	}
	content, structured, err := s.handlers["travel"](context.Background(), args, nil, nil, nil)
	if err != nil {
		t.Fatalf("%s %v via %v: %v", intent, params, outer, err)
	}
	r, ok := structured.(travelSmartResult)
	if !ok || r.DispatchedTo != intent || len(r.UnrecognizedParams) != 0 || len(content) == 0 {
		t.Fatalf("not dispatched to %s: %+v", intent, structured)
	}
	var data catalogPayload
	raw, err := json.Marshal(r.Result)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatalf("unexpected %s payload: %v", intent, err)
	}
	return data
}

func TestTravelCatalogCoverageAndSchema(t *testing.T) {
	s := NewServer()
	all := travelCatalog(t, s, "providers_list", nil).Sources
	seen := map[sources.Category]map[string]bool{}
	for _, e := range all {
		if e.ID == "" || e.Configuration == "" || e.Kind == "" || e.Family == "" || len(e.SearchTools) == 0 || e.SellerScope == "" || e.Sellers == nil {
			t.Errorf("incomplete source %+v", e)
		}
		if !slices.IsSorted(e.Sellers) || e.SellersComplete != (e.SellerScope == "full") {
			t.Errorf("inconsistent static seller list: %+v", e)
		}
		for _, tool := range e.SearchTools {
			if s.handlers[tool] == nil || s.toolDefs[tool].InputSchema.Properties["sources"].Type != "array" {
				t.Errorf("%s points to a search without source selection: %s", e.ID, tool)
			}
		}
		if seen[e.Category] == nil {
			seen[e.Category] = map[string]bool{}
		}
		if seen[e.Category][e.ID] {
			t.Errorf("duplicate channel in category: %+v", e)
		}
		seen[e.Category][e.ID] = true
	}
	tools := map[sources.Category]string{
		sources.Hotels: "search_accommodations", sources.Flights: "search_flights",
		sources.Ground: "search_ground", sources.Cars: "search_cars",
	}
	for category, name := range tools {
		data := travelCatalog(t, s, "list_filters", map[string]any{"category": string(category)})
		schema := s.toolDefs[name].InputSchema
		if data.Tool != name || !reflect.DeepEqual(data.Parameters, schema) {
			t.Fatalf("%s does not expose the %s input schema", category, name)
		}
		bySource := data.BySource
		ids := sources.Valid(category)
		if len(bySource) != len(ids) || len(seen[category]) != len(ids) {
			t.Fatalf("%s expected %d sources, got %d entries and %d filters", category, len(ids), len(seen[category]), len(bySource))
		}
		for _, id := range ids {
			keys, ok := bySource[id]
			if !ok || !seen[category][id] || !slices.IsSorted(keys) {
				t.Errorf("missing or unsorted %s.%s: %v", category, id, keys)
			}
			for i, key := range keys {
				if _, ok := schema.Properties[key]; !ok {
					t.Errorf("%s.%s lists %q absent from %s", category, id, key, name)
				}
				if i > 0 && key == keys[i-1] {
					t.Errorf("duplicate %s.%s field %q", category, id, key)
				}
			}
		}
	}
}

func TestTravelCatalogSourceScopes(t *testing.T) {
	s := NewServer()
	for _, tc := range []struct {
		outer, inner   []string
		provider, want string
	}{
		{[]string{"google"}, nil, "", "google_flights"},
		{nil, []string{"google"}, "", "google_flights"},
		{[]string{"google", "kiwi"}, []string{"google_flights"}, "google", "google_flights"},
		{[]string{"kiwi"}, []string{"all"}, "", "kiwi"},
		{[]string{"go2trip", "trvl.pricewin"}, nil, "pricewin", "pricewin"},
	} {
		params := map[string]any{"category": "flights", "provider": tc.provider}
		if tc.inner != nil {
			params["sources"] = tc.inner
		}
		data := travelCatalog(t, s, "list_filters", params, tc.outer...)
		bySource := data.BySource
		if len(bySource) != 1 || len(bySource[tc.want]) == 0 {
			t.Errorf("wanted only %s with %+v, got %v", tc.want, tc, bySource)
		}
	}
	for _, intent := range []string{"providers_list", "list_sources", "list_filters", "list_amenities"} {
		for _, params := range []map[string]any{{"sources": []any{"openbnb"}}, {"provider": "openbnb"}} {
			_, _, err := s.handlers["travel"](context.Background(), map[string]any{"intent": intent, "sources": []any{"pricewin"}, "params": params}, nil, nil, nil)
			if err == nil {
				t.Errorf("%s widened source scope with %v", intent, params)
			}
		}
	}
}

func TestTravelCatalogMonthlyEligibility(t *testing.T) {
	s := NewServer()
	for _, tc := range []struct {
		start, end string
		want       bool
		rentalEnd  string
	}{
		{"2027-02-01", "2027-02-04", false, ""},
		{"2027-02-01", "2027-02-22", false, ""},
		{"2027-02-01", "2027-02-23", true, "2027-03-01"},
		{"2027-02-01", "2027-03-01", true, ""},
		{"2028-01-31", "2028-02-28", true, "2028-02-29"},
		{"2028-01-31", "2028-02-29", true, ""},
	} {
		rows := travelCatalog(t, s, "providers_list", map[string]any{"category": "hotels", "check_in": tc.start, "check_out": tc.end}, "wunderflats", "flatio").Sources
		if len(rows) != 2 {
			t.Fatalf("source restriction lost: %v", rows)
		}
		for _, e := range rows {
			switch e.ID {
			case "wunderflats":
				if e.Minimum != "calendar_month" || e.SearchMinNights != 22 || e.RentalCheckOut != tc.rentalEnd || e.Eligible == nil || *e.Eligible != tc.want {
					t.Errorf("bad eligibility for %+v: %+v", tc, e)
				}
			case "flatio":
				if e.Eligible != nil || e.Minimum != "" || e.SearchMinNights != 0 || e.RentalCheckOut != tc.rentalEnd || e.MonthlyEligible == nil || *e.MonthlyEligible != tc.want {
					t.Errorf("mixed-unit provider marked monthly-only: %+v", e)
				}
			default:
				t.Fatalf("unexpected source %+v", e)
			}
		}
	}
	for _, end := range []string{"", "2027-02-01", "2027-01-29", "2027-02-30"} {
		args := map[string]any{"intent": "providers_list", "params": map[string]any{"check_in": "2027-02-01", "check_out": end}}
		if _, _, err := s.handlers["travel"](context.Background(), args, nil, nil, nil); err == nil {
			t.Errorf("invalid dates accepted: %v", args)
		}
	}
}

func TestTravelCatalogOccupancy(t *testing.T) {
	s := NewServer()
	rows := travelCatalog(t, s, "providers_list", map[string]any{"category": "hotels"}, "hotelscombined", "google_hotels", "openbnb").Sources
	want := map[string]string{"hotelscombined": "unsupported", "google_hotels": "ages", "openbnb": "count_only"}
	if len(rows) != len(want) {
		t.Fatalf("missing occupancy details: %+v", rows)
	}
	for _, row := range rows {
		if row.ID != "google_hotels" && row.MaxRooms != 1 || row.ChildrenInput != want[row.ID] {
			t.Errorf("wrong occupancy for %+v", row)
		}
	}
	fields := travelCatalog(t, s, "list_filters", map[string]any{"provider": "hotelscombined"}).BySource["hotelscombined"]
	for _, key := range []string{"min_price", "max_price"} {
		if !slices.Contains(fields, key) {
			t.Errorf("missing HotelsCombined filter %s", key)
		}
	}
	for _, key := range []string{"rooms", "children_ages", "currency"} {
		if slices.Contains(fields, key) {
			t.Errorf("HotelsCombined does not send %s to the upstream search", key)
		}
	}
}

func TestTravelCatalogAmenityMappings(t *testing.T) {
	s := NewServer()
	out := travelCatalog(t, s, "list_amenities", nil)
	bySource := out.BySource
	byAmenity := out.Amenities
	if len(bySource) != len(sources.Valid(sources.Hotels)) {
		t.Fatalf("omitted accommodation channels: %v", bySource)
	}
	for id, items := range bySource {
		if !slices.Equal(items, sources.ListAmenities(id)) || !slices.IsSorted(items) {
			t.Fatalf("runtime and catalog disagree for %s: %v", id, items)
		}
		for _, item := range items {
			if !slices.Contains(byAmenity[item], id) {
				t.Errorf("missing reverse mapping %s.%s", id, item)
			}
			if sources.AmenityCode(id, item) == "" && (id != "hotelscombined" || sources.HotelsCombinedFreebie(item) == "") {
				t.Errorf("advertised without code %s.%s", id, item)
			}
		}
	}
	for item, ids := range byAmenity {
		for _, id := range ids {
			if !slices.Contains(bySource[id], item) {
				t.Errorf("missing forward mapping %s.%s", id, item)
			}
		}
	}
	narrowed := travelCatalog(t, s, "list_amenities", map[string]any{"sources": []any{"openbnb"}}, "openbnb", "google_hotels")
	if len(narrowed.BySource) != 1 || !slices.Equal(narrowed.Amenities["washer"], []string{"openbnb"}) {
		t.Fatalf("wrong narrowed amenities: %v", narrowed)
	}
}
