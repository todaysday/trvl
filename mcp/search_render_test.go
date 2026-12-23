package mcp

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRenderSearchContentChannelsAndRows(t *testing.T) {
	page := map[string]any{"count": 1, "next_page_token": "p_test", "offers": []any{map[string]any{"name": "А\tB\nC", "price": 0, "free_cancellation": false, "detail_id": "d_test", "sources": []any{map[string]any{"seller": "one", "price": 12, "currency": "EUR", "url": "https://example.org"}}}}}
	before, _ := json.Marshal(page)
	blocks, meta := renderSearchContent("search_cars", true, page)
	text := blocks[0].Text
	for _, want := range []string{"[offers]", "[sources]", "А B C", "false", "d_test", "https://example.org", "next_page_token=p_test"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q: %s", want, text)
		}
	}
	if _, ok := meta["offers"]; ok {
		t.Fatal("cards in compact metadata")
	}
	after, _ := json.Marshal(page)
	if string(before) != string(after) {
		t.Fatal("input mutated")
	}
	full, structured := renderSearchContent("search_cars", false, page)
	if _, ok := structured["offers"]; !ok {
		t.Fatal("cards missing from full result")
	}
	if strings.Contains(full[0].Text, "d_test") {
		t.Fatal("card repeated in summary")
	}
}

func TestRenderSearchDictionaryOnlyWhenSmaller(t *testing.T) {
	rows := make([]any, 30)
	for i := range rows {
		rows[i] = map[string]any{"amenities": []any{"Very long repeated amenity"}}
	}
	blocks, _ := renderSearchContent("search_hotels", true, map[string]any{"hotels": rows})
	if !strings.Contains(blocks[0].Text, "[hotels_amenities]") || !strings.Contains(blocks[0].Text, "amenities_ids") {
		t.Fatal(blocks[0].Text)
	}
	blocks, _ = renderSearchContent("search_hotels", true, map[string]any{"hotels": rows[:1]})
	if strings.Contains(blocks[0].Text, "amenities_ids") {
		t.Fatal(blocks[0].Text)
	}
}

func TestRenderNestedLinksAndCurrency(t *testing.T) {
	page := map[string]any{"rows": []any{map[string]any{"currency": "EUR", "detail_id": "d_1", "source_refs": []any{map[string]any{"source": "vendor", "url": "https://example.org/booking", "id": "secret"}}, "sources": []any{map[string]any{"seller": "one", "legs": []any{map[string]any{"flight_number": "AB123"}}}}}}, "section": "flights", "page_count": 1}
	blocks, meta := renderSearchContent("search_flights", true, page)
	text := blocks[0].Text
	for _, want := range []string{"currency=EUR", "[source_links]", "https://example.org/booking", "[sources_legs]", "parent_seq", "AB123"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q: %s", want, text)
		}
	}
	if strings.Contains(text, "secret") {
		t.Fatal("technical id exposed")
	}
	if meta["currency"] != "EUR" {
		t.Fatal(meta)
	}
	if len(blocks[0].Annotations.Audience) != 2 {
		t.Fatal("missing audiences")
	}
	full, _ := renderSearchContent("search_flights", false, map[string]any{"section": "flights", "page_count": 1, "status": "partial", "warnings": []any{"provider unavailable"}})
	for _, want := range []string{"section=flights", "page_count=1", "partial", "provider unavailable"} {
		if !strings.Contains(full[0].Text, want) {
			t.Fatal(full[0].Text)
		}
	}
}

func TestRenderMixedDictionaryValues(t *testing.T) {
	rows := make([]any, 30)
	for i := range rows {
		rows[i] = map[string]any{"amenities": []any{"Very long repeated amenity", false}}
	}
	blocks, _ := renderSearchContent("search_hotels", true, map[string]any{"hotels": rows})
	if strings.Contains(blocks[0].Text, "amenities_ids") || !strings.Contains(blocks[0].Text, "false") {
		t.Fatal(blocks[0].Text)
	}
}
