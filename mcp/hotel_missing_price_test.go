package mcp

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestHotelMissingPriceMCP(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	h := models.HotelResult{Name: "No rate", HotelID: "ChIJrate", SourceRefs: []models.SourceRef{{Source: "google_hotels", Namespace: "google_hotel_id", ID: "ChIJrate"}}, Sources: []models.PriceSource{{Provider: "google_hotels", Currency: "USD"}}}
	models.FinalizeHotelResultPriceTrust(&h, "USD", time.Now(), nil)
	stubHotelSearch(t, []models.HotelResult{h})
	for _, compact := range []bool{false, true} {
		got := callGroundTool(t, "search_hotels", mergeArgs(budgetHotelArgs, map[string]any{"compact": compact}))
		body := replyBody(t, got)
		var detailID string
		if compact {
			rows := compactSectionRows(got.userText, "hotels")
			if len(rows) != 1 || rows[0]["price"] != "" || rows[0]["price_provenance"] != "unavailable" || rows[0]["price_warnings"] == "" {
				t.Fatalf("missing compact price metadata: %+v", rows)
			}
			detailID = rows[0]["detail_id"]
		} else {
			row := body["hotels"].([]any)[0].(map[string]any)
			if price, ok := row["price"]; !ok || price != nil || row["price_provenance"] != "unavailable" || row["price_warnings"] == nil {
				t.Fatalf("missing price compact=%v: %+v", compact, row)
			}
			src := row["sources"].([]any)[0].(map[string]any)
			if price, ok := src["price"]; !ok || price != nil {
				t.Fatalf("zero source: %v", src)
			}
			detailID = argString(row, "detail_id")
		}
		entry, ok := NewServer().loadDetail(detailID)
		if !ok {
			t.Fatalf("detail unavailable: %s", detailID)
		}
		snap := entry["search_snapshot"].(map[string]any)
		if price, ok := snap["price"]; !ok || price != nil || snap["price_provenance"] != "unavailable" {
			t.Fatalf("snapshot: %+v", snap)
		}
	}
	msg := hotelSummary(&models.HotelSearchResult{Success: true, UnpricedOmitted: 2}, "Coron")
	if !strings.Contains(msg, "2 listings without a usable nightly rate") || strings.Contains(msg, "0/night") {
		t.Error(msg)
	}
}

func TestHotelMissingPriceDoesNotHideRoomQuotes(t *testing.T) {
	h := hotelWithDetails{HotelResult: models.HotelResult{Name: "Missing", RoomTypes: []models.Room{{Name: "Original"}}},
		RoomTypes: []hotels.RoomType{{Name: "Double", Currency: "USD", InventoryOptions: []models.RoomInventoryQuote{{NightlyPrice: 50, Currency: "USD"}}}}}
	h.VerifiedRate = &hotelVerifiedRate{Price: 50, Currency: "USD"}
	h.DetailErrors = []hotelDetailError{{Scope: "amenities", Code: "unavailable"}}
	raw, err := json.Marshal(h)
	var row map[string]any
	if err != nil || json.Unmarshal(raw, &row) != nil {
		t.Fatalf("encode: %s %v", raw, err)
	}
	if price, ok := row["price"]; !ok || price != nil || row["verified_rate"] == nil || row["detail_errors"] == nil || row["room_types"] == nil {
		t.Fatalf("lost details: %s", raw)
	}
	room := row["room_types"].([]any)[0].(map[string]any)
	if price, ok := room["price"]; !ok || price != nil || room["name"] != "Double" || room["inventory_options"].([]any)[0].(map[string]any)["nightly_price"] != float64(50) {
		t.Fatalf("lost room options: %s", raw)
	}
}
