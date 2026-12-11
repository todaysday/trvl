package mcp

import (
	"slices"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestRentalAndBridgeFilterCatalog(t *testing.T) {
	s := NewServer()
	for source, fields := range map[string][]string{
		"spotahome":       {"location", "check_in", "check_out", "guests", "sort", "max_pages"},
		"landing":         {"location", "check_in", "check_out", "max_pages", "sort"},
		"blueground":      {"location", "check_in", "check_out", "max_pages"},
		"housinganywhere": {"location", "check_in", "check_out", "max_pages", "sort"},
		"flatio":          {"check_in", "check_out", "guests", "max_pages", "sort", "room_type", "property_type", "instant_book", "pets", "min_bedrooms"},
		"ghotels":         {"brands", "special_offers"},
		"pricewin":        {"hotel_name", "area"},
	} {
		got := travelCatalog(t, s, "list_filters", map[string]any{"provider": source}).BySource[source]
		for _, field := range fields {
			if !slices.Contains(got, field) {
				t.Errorf("%s does not advertise %q in %v", source, field, got)
			}
		}
	}
}

func TestMonthlyAlternativesKeepLocationAndType(t *testing.T) {
	h := testMonthlyComparison()
	h.PropertyType, h.Address = "room", "Lisbon, PT"
	_, rows, _ := separateMonthlyAlternatives([]models.HotelResult{h}, models.AccommodationNeed{}, "USD", 1)
	if len(rows) != 1 || rows[0].PropertyType != "room" || rows[0].Address != "Lisbon, PT" {
		t.Fatalf("missing location or type: %+v", rows)
	}
}
