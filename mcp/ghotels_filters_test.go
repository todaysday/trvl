package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Exercise the public accommodations handler, shared search options and
// actual MCP transport. No live backend or native provider is invoked.
func TestGHotelsAccommodationFilters(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("TRVL_NO_GEO", "1")
	calls := make(chan map[string]any, 4)
	s := sdk.NewServer(&sdk.Implementation{Name: "ghotels", Version: "fixture"}, nil)
	s.AddTool(&sdk.Tool{Name: "search_hotels", InputSchema: map[string]any{"type": "object"}}, func(_ context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		var args map[string]any
		if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
			return nil, err
		}
		calls <- args
		return &sdk.CallToolResult{StructuredContent: map[string]any{"results": []any{}}, Content: []sdk.Content{}}, nil
	})
	srv := httptest.NewServer(sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return s }, &sdk.StreamableHTTPOptions{Stateless: true, JSONResponse: true}))
	t.Cleanup(srv.Close)
	cfg := filepath.Join(home, "bridge.json")
	if err := os.WriteFile(cfg, []byte(fmt.Sprintf(`{"mcpServers":{"ghotels":{"url":%q}}}`, srv.URL)), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRVL_MCP_CONFIG", cfg)

	props := searchAccommodationsTool().InputSchema.Properties
	if props["brands"].Type != "array" || props["special_offers"].Type != "boolean" || props["brand"].Type != "string" {
		t.Fatal("ghotels filters missing or shared name filter overwritten")
	}
	args := map[string]any{"location": "Chicago", "check_in": "2099-05-03", "check_out": "2099-05-06", "sources": []any{"ghotels"},
		"brands": []any{"Hilton", "Best Western", "FOUR-SEASONS", "hilton"}, "special_offers": true, "min_rating": 8.0}
	for _, filtered := range []bool{true, false} {
		if !filtered {
			delete(args, "brands")
			delete(args, "special_offers")
			args["brand"] = "ibis"
		}
		_, _, err := handleSearchAccommodations(context.Background(), args, nil, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(calls) != 1 {
			t.Fatalf("got %d calls, want one", len(calls))
		}
		got := <-calls
		if filtered {
			if !reflect.DeepEqual(got["brands"], []any{"BEST_WESTERN", "FOUR_SEASONS", "HILTON"}) || got["special_offers"] != true || got["min_guest_rating"] != 4.0 {
				t.Fatalf("filters lost across the bridge: %v", got)
			}
		} else if got["brands"] != nil || got["special_offers"] != nil || got["brand"] != nil {
			t.Fatalf("local brand substring leaked into initial provider filtering: %v", got)
		}
	}
	for _, bad := range []any{[]any{"Hilton", "unknown"}, []any{42}, true} {
		args["brands"] = bad
		if _, _, err := handleSearchAccommodations(context.Background(), args, nil, nil, nil); err == nil || len(calls) != 0 {
			t.Fatalf("invalid brand list %v reached discovery", bad)
		}
	}
}

// Unsupported source-specific filters do not participate in validation or
// the shared search key. Invalid inputs for a selected source must fail
// before an unintentionally broader search is sent.
func TestGHotelsAndPriceWinFilterScope(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	args := func(ids ...string) map[string]any {
		a := map[string]any{"location": "Chicago", "check_in": "2099-05-03", "check_out": "2099-05-06", "brand": "ibis"}
		if len(ids) > 0 {
			a["sources"] = ids
		}
		return a
	}
	for _, tc := range []struct {
		source, other, key string
		value              any
	}{
		{"ghotels", "pricewin", "brands", []any{"unknown"}},
		{"ghotels", "pricewin", "brands", nil},
		{"ghotels", "pricewin", "special_offers", "true"},
		{"pricewin", "ghotels", "hotel_name", []any{"hotel"}},
		{"pricewin", "ghotels", "area", map[string]any{}},
		{"pricewin", "ghotels", "area", "   "},
	} {
		for _, source := range []string{tc.source, tc.other} {
			a := args(source)
			a[tc.key] = tc.value
			r, err := buildHotelSearchRequest(a)
			if source == tc.source {
				if err == nil {
					t.Fatalf("%s ignored invalid %s", source, tc.key)
				}
			} else if err != nil || r.Options.Brand != "ibis" || r.Options.Area != "" || r.Options.HotelName != "" ||
				len(r.Options.Brands) > 0 || r.Options.SpecialOffers {
				t.Fatalf("%s was affected by %s for %s: %+v, %v", source, tc.key, tc.source, r.Options, err)
			}
		}
	}
	for _, ids := range [][]string{nil, {"ghotels", "pricewin"}, {"pricewin"}, {"ghotels"}, {"openbnb"}} {
		a := args(ids...)
		a["brands"], a["special_offers"] = []any{"Hilton"}, true
		a["hotel_name"], a["area"] = " Name ", " Area "
		r, err := buildHotelSearchRequest(a)
		if err != nil {
			t.Fatal(err)
		}
		wantG := len(ids) != 1 || ids[0] == "ghotels"
		wantP := len(ids) != 1 || ids[0] == "pricewin"
		o := r.Options
		if o.Brand != "ibis" || o.SpecialOffers != wantG || (len(o.Brands) > 0) != wantG ||
			(o.HotelName != "") != wantP || (o.Area != "") != wantP {
			t.Fatalf("wrong selected filters for %v: %+v", ids, o)
		}
	}
}
