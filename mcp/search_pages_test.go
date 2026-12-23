package mcp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestSearchPagesPinnedRowsAndExpiry(t *testing.T) {
	for _, kind := range []string{"hotels", "flights"} {
		t.Run(kind, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			cache := t.TempDir()
			t.Setenv("TRVL_DETAIL_CACHE_DIR", cache)
			const n = 155
			field, args := "name", budgetHotelArgs
			if kind == "hotels" {
				stubHotelSearch(t, budgetHotelFixture(n, 1350))
			} else {
				field, args = "booking_url", budgetFlightArgs
				stubFlightSearch(t, budgetFlightFixture(n, 1350))
			}
			first := callGroundTool(t, "search_"+kind, args)
			assertSearchResultUnder200K(t, first)
			body := replyBody(t, first)
			token := argString(body, "next_page_token")
			if token == "" {
				t.Fatalf("missing token, error %v: %v", first.errText, body["page_unavailable"])
			}
			original := token
			seen := map[string]bool{}
			lastPrice := -1.0
			add := func(m map[string]any) {
				for _, s := range rowNames(m, kind, field) {
					if s == "" || seen[s] {
						t.Fatal("missing/duplicate result")
					}
					seen[s] = true
				}
				rows, _ := m[kind].([]any)
				for _, raw := range rows {
					row := raw.(map[string]any)
					price, ok := row["price"].(float64)
					if !ok {
						t.Fatalf("missing price in %s row: %v", kind, row)
					}
					if price < lastPrice {
						t.Fatalf("%s page price order regressed: %.2f after %.2f", kind, price, lastPrice)
					}
					lastPrice = price
				}
			}
			add(body)
			// Even a fresh server can continue. A reissued provider call is a failure.
			prevSearch := searchHotelsFunc
			t.Cleanup(func() { searchHotelsFunc = prevSearch })
			searchHotelsFunc = func(context.Context, string, hotels.HotelSearchOptions) (*models.HotelSearchResult, error) {
				t.Fatal("unexpected live search")
				return nil, nil
			}
			for step := 0; token != ""; step++ {
				if step > 12 {
					t.Fatal("cycle")
				}
				got := callGroundTool(t, "travel", map[string]any{"intent": "search_page", "params": map[string]any{"page_token": token}})
				assertSearchResultUnder200K(t, got)
				next := replyBody(t, got)
				if got.isError || next["from_snapshot"] != true || next["section"] != kind || next["captured_at"] == nil {
					t.Fatalf("page error: %.240s %v", got.errText, next["status"])
				}
				add(next)
				for _, row := range next[kind].([]any) {
					id := argString(row.(map[string]any), "detail_id")
					v, ok := NewServer().loadDetail(id)
					if !ok || v["captured_at"] != next["captured_at"] {
						t.Fatal("lost detail provenance")
					}
					break
				}
				token = argString(next, "next_page_token")
			}
			if len(seen) != n {
				t.Fatalf("%d of %d returned", len(seen), n)
			}
			expired := time.Now().Add(-11 * time.Minute)
			if err := os.Chtimes(filepath.Join(cache, original), expired, expired); err != nil {
				t.Fatal(err)
			}
			if got := callGroundTool(t, "search_page", map[string]any{"page_token": original}); got.structured["status"] != "expired" {
				t.Fatalf("expired: %v %s", got.structured["status"], got.errText)
			}
			for _, bad := range []string{"../" + original, "d_" + original[2:], "p_123"} {
				if got := callGroundTool(t, "search_page", map[string]any{"page_token": bad}); !got.isError {
					t.Fatal("invalid page key accepted")
				}
			}
		})
	}
}

func TestCompactDiscoveryAndFlightEvidence(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	rows := budgetHotelFixture(18, 850)
	for i := range rows {
		rows[i].SourceRefs = []models.SourceRef{{Source: "openbnb", ID: rows[i].HotelID}}
		rows[i].SourceDetails = []models.HotelSourceDetails{{Source: "openbnb", Details: json.RawMessage(`{"gallery":"` + strings.Repeat("g", 22000) + `"}`), RelaxedAmenities: []string{"wifi"}}}
	}
	stubHotelSearch(t, rows)
	got := callGroundTool(t, "search_hotels", mergeArgs(budgetHotelArgs, map[string]any{"compact": true}))
	assertSearchResultUnder200K(t, got)
	if got.isError || bodyInt(got.structured, "count") != 18 {
		t.Fatalf("compact count %v, %s", got.structured["count"], got.errText)
	}
	if got.structured["hotels"] != nil || !strings.Contains(got.userText, "relaxed_amenities") || len(compactSectionRows(got.userText, "hotels")) != 18 || len(rows[0].SourceDetails[0].Details) == 0 {
		t.Fatal("lost filter evidence, details or original data")
	}
}

func TestStayAlternativesAndGooglePriceControls(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	args := mergeArgs(budgetHotelArgs, map[string]any{"sources": []string{"google_hotels"}, "rooms": 1, "guests": 2, "free_cancellation": true, "compact": true})
	req, err := buildHotelSearchRequest(args)
	if err != nil {
		t.Fatal(err)
	}
	r := &models.HotelSearchResult{ProviderStatuses: []models.ProviderStatus{{ID: "google_hotels", Status: models.StatusRateLimited}}}
	choices := staySuggestions(context.Background(), "search_hotels", args, r, req.Options)
	if len(choices) != 1 || choices[0].Params["compact"] != true || choices[0].Params["free_cancellation"] != true || choices[0].Params["check_in"] != args["check_in"] || !slices.Contains(choices[0].Params["sources"].([]string), "trivago") || args["sources"].([]string)[0] != "google_hotels" {
		t.Fatalf("wrong options %v", choices)
	}
	req.Options.SpecialOffers = true
	if len(staySuggestions(context.Background(), "search_hotels", args, r, req.Options)) != 0 {
		t.Fatal("special offers must not be dropped")
	}
	args["force_refresh"] = true
	args["max_price_age"] = 45
	req, err = buildHotelSearchRequest(args)
	if err != nil || !req.Options.ForceRefresh || req.Options.MaxPriceAge == nil || *req.Options.MaxPriceAge != 45 {
		t.Fatalf("bad price policy: %v", err)
	}
	args["max_price_age"] = -1
	if _, err = buildHotelSearchRequest(args); err == nil {
		t.Fatal("invalid price age")
	}
}
