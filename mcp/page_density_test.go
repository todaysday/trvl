package mcp

import (
	"slices"
	"strings"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestSavedPageDensity(t *testing.T) {
	left, right := &resultPage{Section: "hotels"}, &resultPage{Section: "hotels"}
	for i := 0; i < 18; i++ {
		row := map[string]any{"name": i, "description": strings.Repeat("x", 2400)}
		if i == 17 {
			right.Rows = append(right.Rows, row)
		} else {
			left.Rows = append(left.Rows, row)
		}
	}
	balanceSavedPages(left, right)
	if len(right.Rows) != 9 || len(left.Rows) != 9 {
		t.Fatalf("unbalanced pages: %d %d", len(left.Rows), len(right.Rows))
	}
	for i, r := range slices.Concat(left.Rows, right.Rows) {
		if r["name"] != i {
			t.Fatal("ranking changed")
		}
	}
	left.Rows = left.Rows[:7]
	right.Rows = []map[string]any{{"name": 7, "description": strings.Repeat("y", 45100)}}
	balanceSavedPages(left, right)
	if len(right.Rows) != 1 {
		t.Fatal("overfilled a page with a large result")
	}
	right.Rows = []map[string]any{{"name": 7}}
	right.Section = "rejected_offers"
	balanceSavedPages(left, right)
	if len(right.Rows) != 1 {
		t.Fatal("combined incompatible sections")
	}
}

func TestCompactHotelReferences(t *testing.T) {
	ref := models.SourceRef{Source: "openbnb", ID: "17", Namespace: "airbnb", URL: "https://example.test/rooms/17"}
	plain := models.SourceRef{Source: ref.Source, URL: ref.URL}
	original := []models.HotelResult{{SourceRefs: []models.SourceRef{plain, ref}, Sources: []models.PriceSource{{Provider: "openbnb", SourceRefs: []models.SourceRef{ref}}}}}
	h := discoveryRows(original, false)[0]
	if len(h.SourceRefs) != 1 || h.SourceRefs[0] != ref || len(h.Sources[0].SourceRefs) != 0 || len(original[0].SourceRefs) != 2 || len(original[0].Sources[0].SourceRefs) != 1 {
		t.Fatalf("lost property provenance: %+v", h)
	}
	for _, other := range []models.SourceRef{{Source: "other", URL: ref.URL}, {Source: ref.Source, URL: ref.URL, Kind: "quote"}, {Source: ref.Source, URL: ref.URL, ID: "99"}, {Source: ref.Source, URL: ref.URL + "?different=true"}} {
		if got := compactHotelRefs([]models.SourceRef{ref, other}); len(got) != 2 {
			t.Fatalf("removed distinct reference %+v", other)
		}
	}
}
