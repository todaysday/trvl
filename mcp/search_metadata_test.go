package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

func metadataHotel() models.HotelResult {
	h := budgetHotel(0, 85, 8.2, 0)
	h.HotelID = budgetAccHotelID
	h.SourceRefs = []models.SourceRef{
		{Source: "google_hotels", ID: h.HotelID},
		{Source: "pricewin", ID: "opaque-42", Namespace: "opentravel", Kind: "property"},
	}
	h.Sources = []models.PriceSource{
		{Provider: "pricewin", Seller: "Booking.com"},
		{Provider: "pricewin", Seller: "Agoda"},
		{Provider: "pricewin", Seller: "Agoda"},
	}
	return h
}

func TestSearchMetadataHotelResponseAndStatelessFallback(t *testing.T) {
	h := metadataHotel()
	stubHotelSearch(t, []models.HotelResult{h})
	args := mergeArgs(budgetHotelArgs, map[string]any{"guests": 4, "rooms": 2, "children_ages": []int{5, 8}})
	want := map[string]any{"check_in": budgetHotelArgs["check_in"], "check_out": budgetHotelArgs["check_out"], "category": "hotels", "adults": float64(2), "rooms": float64(2), "children_ages": []any{float64(5), float64(8)}}
	for _, writable := range []bool{true, false} {
		path := filepath.Join(t.TempDir(), "details")
		if !writable {
			if err := os.WriteFile(path, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("TRVL_DETAIL_CACHE_DIR", path)
		got := callGroundTool(t, "search_hotels", args)
		if got.isError {
			t.Fatalf("search_hotels: %s", got.errText)
		}
		assertUnderPromise(t, got)
		assertTextCopyMatches(t, got)
		body := replyBody(t, got)
		params, _ := body["detail_params"].(map[string]any)
		for key, value := range want {
			if !reflect.DeepEqual(params[key], value) {
				t.Errorf("detail_params.%s = %v, want %v", key, params[key], value)
			}
		}
		sellers, _ := body["observed_sellers"].(map[string]any)
		if !reflect.DeepEqual(sellers["pricewin"], []any{"Agoda", "Booking.com"}) {
			t.Errorf("seller inventory = %v", sellers)
		}
		rows, _ := body["hotels"].([]any)
		if len(rows) != 1 {
			t.Fatal("expected one hotel")
		}
		row := rows[0].(map[string]any)
		if !slices.Equal(rowNames(row, "source_refs", "id"), []string{h.HotelID, "opaque-42"}) {
			t.Errorf("property references lost: %v", row["source_refs"])
		}
		if id, _ := row["detail_id"].(string); (id != "") != writable {
			t.Errorf("detail_id present = %v, writable = %v", id != "", writable)
		}
	}
}

func TestSearchMetadataOffersCarryOnlyUnambiguousSourceRefs(t *testing.T) {
	t.Setenv("TRVL_DETAIL_CACHE_DIR", filepath.Join(t.TempDir(), "details"))
	h := metadataHotel()
	stubHotelSearch(t, []models.HotelResult{h})
	stubBudgetAccRooms(t, 2, 0)
	got := callGroundTool(t, "search_accommodations", budgetAccArgs)
	if got.isError {
		t.Fatalf("search_accommodations: %s", got.errText)
	}
	assertTextCopyMatches(t, got)
	for _, section := range []string{"offers", "rejected_offers"} {
		rows, _ := replyBody(t, got)[section].([]any)
		if len(rows) != 1 {
			t.Errorf("expected one %s row, got %d", section, len(rows))
			continue
		}
		row := rows[0].(map[string]any)
		data, _ := json.Marshal(row["source_refs"])
		var refs []models.SourceRef
		if err := json.Unmarshal(data, &refs); err != nil || !reflect.DeepEqual(refs, h.SourceRefs) {
			t.Errorf("%s source_refs = %s, want %v", section, data, h.SourceRefs)
		}
	}
	c := searchCapture{hotels: []models.HotelResult{h}}
	for _, row := range []map[string]any{{"property_name": h.Name}, {"property_id": h.HotelID, "property_name": "Other hotel"}, {"property_id": "other"}} {
		if refs := c.offerRefs(row); len(refs) != 0 {
			t.Errorf("matched unrelated references for %v", row)
		}
	}
	c.hotels = append(c.hotels, h)
	if refs := c.offerRefs(map[string]any{"property_name": h.Name, "property_id": h.HotelID}); len(refs) != 0 {
		t.Error("ambiguous property received another row's references")
	}
}

func TestSearchMetadataSellersIncludeTrimmedRows(t *testing.T) {
	t.Setenv("TRVL_DETAIL_CACHE_DIR", filepath.Join(t.TempDir(), "details"))
	rows := budgetHotelFixture(60, 1800)
	// Last row is pinned by the summary, the penultimate should be omitted.
	omitted := &rows[len(rows)-2]
	omitted.Sources = []models.PriceSource{{Provider: "pricewin", Seller: "Tail seller"}}
	stubHotelSearch(t, rows)
	for _, via := range []string{"search_hotels", "travel"} {
		got := callHotelsVia(t, via)
		if got.isError {
			t.Fatalf("%s: %s", via, got.errText)
		}
		assertUnderPromise(t, got)
		assertPointerReply(t, got)
		body := replyBody(t, got)
		if bodyInt(body, "budget_omitted") == 0 || slices.Contains(rowNames(body, "hotels", "name"), omitted.Name) {
			t.Fatalf("%s fixture did not trim the expected row", via)
		}
		sellers, _ := body["observed_sellers"].(map[string]any)
		if !reflect.DeepEqual(sellers["pricewin"], []any{"Tail seller"}) {
			t.Errorf("%s omitted row's seller missing: %v", via, sellers)
		}
	}
}

func TestSearchMetadataCountsJSONMirrorAgainstBudget(t *testing.T) {
	t.Setenv("TRVL_DETAIL_CACHE_DIR", filepath.Join(t.TempDir(), "details"))
	c := searchCapture{category: sources.Hotels, server: &Server{}}
	ctx := context.WithValue(context.Background(), captureKey{}, &c)
	h := metadataHotel()
	h.Description = strings.Repeat("a", 19_000)
	result := &models.HotelSearchResult{Success: true, Count: 1, Hotels: []models.HotelResult{h}}
	captureHotels(ctx, hotelSearchRequest{CheckIn: "2027-03-10", CheckOut: "2027-03-11", Options: hotels.HotelSearchOptions{Guests: 2}}, result.Hotels)
	var evidence []models.PriceSource
	for i := 0; i < 120; i++ {
		evidence = append(evidence, models.PriceSource{Provider: "pricewin", Seller: fmt.Sprintf("Seller %03d %s", i, strings.Repeat("x", 50))})
	}
	captureSellers(ctx, evidence)
	content, err := buildAnnotatedContentBlocks("One hotel", result)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(ToolCallResult{Content: content, StructuredContent: result})
	if err != nil || len(raw) >= replyBudget {
		t.Fatalf("unannotated mirror should fit: %d bytes, %v", len(raw), err)
	}
	content, body := c.annotate(content, result)
	raw, err = json.Marshal(ToolCallResult{Content: content, StructuredContent: body})
	if err != nil || len(raw) >= replyBudget {
		t.Fatalf("metadata and content exceeded reply budget: %d bytes, %v", len(raw), err)
	}
	if len(content) < 2 || content[1].Text != structuredOnlyNote {
		t.Fatal("stale or oversized JSON mirror retained after annotation")
	}
	if !strings.Contains(string(raw), "Seller 119") || !strings.Contains(string(raw), h.HotelID) {
		t.Fatal("seller inventory or hotel was dropped despite fitting without the duplicate")
	}
}

func TestSearchMetadataNearLimitKeepsPointerReplyUnderPromise(t *testing.T) {
	t.Setenv("TRVL_DETAIL_CACHE_DIR", filepath.Join(t.TempDir(), "details"))
	c := searchCapture{category: sources.Hotels, server: &Server{}, stay: map[string]any{
		"category": "hotels", "check_in": "2027-02-01", "check_out": "2027-02-11", "adults": 2, "rooms": 1,
		// Simulate parameter metadata larger than the normal 2 KB headroom.
		"children_ages": make([]int, 1100),
	}}
	content := pointerContentBlocks("One hotel")
	body := map[string]any{"hotels": []any{map[string]any{"hotel_id": "opaque"}}}
	// A field named "pad" adds nine bytes of punctuation and key.
	body["pad"] = strings.Repeat("x", replyBudget-encodedSize(ToolCallResult{Content: content, StructuredContent: body})-10)
	if n := encodedSize(ToolCallResult{Content: content, StructuredContent: body}); n != replyBudget-1 {
		t.Fatalf("unexpected fixture size %d", n)
	}
	content, annotated := c.annotate(content, body)
	raw, err := json.Marshal(ToolCallResult{Content: content, StructuredContent: annotated})
	if err != nil || len(raw) >= replyBudgetPromise || !strings.Contains(string(raw), `"hotel_id":"opaque"`) {
		t.Fatalf("oversized reply or missing hotel: %d bytes, %v", len(raw), err)
	}
}

func TestSearchMetadataDoesNotInferGoogleFromAmbiguousOfferID(t *testing.T) {
	h := metadataHotel()
	h.SourceRefs = []models.SourceRef{{Source: "ghotels", ID: "other-id", Namespace: "ghotels"}}
	c := searchCapture{category: sources.Hotels, hotels: []models.HotelResult{h, h}}
	offer := map[string]any{"property_name": h.Name, "property_id": h.HotelID, "source": "booking"}
	if refs := c.references(offer); len(refs) != 0 {
		t.Fatalf("inferred a channel from an ambiguous offer ID: %v", refs)
	}
}
