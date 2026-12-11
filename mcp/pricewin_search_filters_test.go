package mcp

import "testing"

func TestPriceWinSearchInputs(t *testing.T) {
	for _, tool := range []ToolDef{searchAccommodationsTool(), searchHotelsTool()} {
		for _, key := range []string{"hotel_name", "area"} {
			if tool.InputSchema.Properties[key].Type != "string" {
				t.Errorf("missing %s on %s", key, tool.Name)
			}
		}
	}
	args := map[string]any{"location": "London", "check_in": "2031-02-01", "check_out": "2031-02-03", "sources": []any{"pricewin"},
		"hotel_name": " The Hoxton ", "area": " Shoreditch "}
	req, err := buildHotelSearchRequest(normalizeAccommodationSearchArgs(args))
	if err != nil || req.Location != "London" || req.Options.HotelName != "The Hoxton" || req.Options.Area != "Shoreditch" {
		t.Fatalf("wrong hotel scope: %+v err=%v", req, err)
	}
	delete(args, "hotel_name")
	delete(args, "area")
	args["neighborhoods"] = "Shoreditch, Spitalfields"
	args["property_name"] = "Previous result"
	req, err = buildHotelSearchRequest(normalizeAccommodationSearchArgs(args))
	if err != nil || req.Options.HotelName != "" || req.Options.Area != "" {
		t.Fatalf("unintended provider filters: %+v err=%v", req, err)
	}
}
