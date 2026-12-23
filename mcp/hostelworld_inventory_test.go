package mcp

import (
	"slices"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/sources"
)

func TestHostelworldInventoryRequestAndSchema(t *testing.T) {
	prop := hotelSearchInputProperties()["hostelworld_inventory"]
	if prop.Default != "both" || len(prop.Enum) != 3 {
		t.Fatalf("hostelworld_inventory schema = %#v", prop)
	}
	for _, name := range []string{"search_hotels", "search_accommodations"} {
		got := NewServer().toolDefs[name].InputSchema.Properties["hostelworld_inventory"]
		if got.Default != "both" || len(got.Enum) != 3 {
			t.Errorf("%s schema = %#v", name, got)
		}
	}

	args := openBNBSearchArgs(nil)
	args["sources"] = []any{"hostelworld"}
	for _, tc := range []struct {
		value string
		want  string
	}{{"", "both"}, {"beds", "beds"}, {"rooms", "rooms"}, {"both", "both"}} {
		if tc.value == "" {
			delete(args, "hostelworld_inventory")
		} else {
			args["hostelworld_inventory"] = tc.value
		}
		req, err := buildHotelSearchRequest(args)
		if err != nil || req.Options.HostelworldInventory != tc.want {
			t.Errorf("inventory %q -> %q, err=%v", tc.value, req.Options.HostelworldInventory, err)
		}
	}
	args["sources"] = []any{"openbnb"}
	args["hostelworld_inventory"] = "dorms"
	if _, err := buildHotelSearchRequest(args); err != nil {
		t.Errorf("Hostelworld-only value affected OpenBNB search: %v", err)
	}
	args["sources"] = []any{"hostelworld"}
	if _, err := buildHotelSearchRequest(args); err == nil {
		t.Error("unsupported Hostelworld inventory accepted")
	}
}

func TestHostelworldFilterCatalog(t *testing.T) {
	got := searchFilters(sources.Hotels, "hostelworld")
	if !slices.Contains(got, "hostelworld_inventory") {
		t.Fatalf("Hostelworld filters = %v", got)
	}
	if channelKind("hostelworld") == "unavailable" {
		t.Fatal("Hostelworld remains marked unavailable")
	}
}
