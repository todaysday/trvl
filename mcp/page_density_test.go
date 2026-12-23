package mcp

import (
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
	"testing"
)

func TestFullHotelReferenceProvenance(t *testing.T) {
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	ref := models.SourceRef{Source: "openbnb", ID: "17", Namespace: "airbnb", URL: "https://example.test/rooms/17"}
	h := models.HotelResult{Name: "Example", Description: "Full description", SourceRefs: []models.SourceRef{ref}, Sources: []models.PriceSource{{Provider: "openbnb", SourceRefs: []models.SourceRef{ref}}}}
	c := searchCapture{server: NewServer(), tool: "search_hotels", category: sources.Hotels}
	_, v, err := c.prepareSearchPages(&models.HotelSearchResult{Success: true, Hotels: []models.HotelResult{h}})
	if err != nil {
		t.Fatal(err)
	}
	row := v.(map[string]any)["hotels"].([]any)[0].(map[string]any)
	seller := row["sources"].([]any)[0].(map[string]any)
	for _, item := range []map[string]any{row, seller} {
		if item["source_refs"].([]any)[0].(map[string]any)["url"] != ref.URL {
			t.Fatal("lost property reference")
		}
	}
	if row["description"] != h.Description {
		t.Fatal("lost description")
	}
}
