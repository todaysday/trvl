package mcp

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestMonthlyCatalogIncludesMixedRentals(t *testing.T) {
	for _, tc := range []struct {
		end string
		n   int
	}{{"2027-02-22", 0}, {"2027-02-23", 8}, {"2027-03-01", 8}} {
		c := callGroundTool(t, "providers_list", map[string]any{"category": "hotels", "check_in": "2027-02-01", "check_out": tc.end})
		if c.isError {
			t.Fatal(c.errText)
		}
		assertUnderPromise(t, c)
		result := replyBody(t, c)
		ids, ok := result["monthly_sources"].([]any)
		if !ok || len(ids) != tc.n {
			t.Fatalf("got monthly_sources %v for %s", ids, tc.end)
		}
		for _, item := range result["sources"].([]any) {
			row := item.(map[string]any)
			id := argString(row, "id")
			if id != "flatio" && !hotels.MonthlyOnlyProvider(id) {
				continue
			}
			if id == "flatio" && (row["monthly_mode"] != "mixed" || row["date_eligible"] != nil) {
				t.Fatal("mixed rates restricted to monthly dates")
			}
			if row["monthly_date_eligible"] != (tc.n > 0) || slices.Contains(ids, any(id)) != (tc.n > 0) {
				t.Fatalf("catalog lost %v", row)
			}
		}
	}
}

func stubDateAlternatives(t *testing.T, exact []models.HotelResult, n int) {
	t.Helper()
	stubHotelSearch(t, nil)
	searchHotelsFunc = func(_ context.Context, _ string, opts hotels.HotelSearchOptions) (*models.HotelSearchResult, error) {
		if opts.CheckOut != "2027-02-23" || !opts.DiscoverPartialStays {
			t.Errorf("changed dates or missed partial search: %s", opts.CheckOut)
		}
		meta := &models.HotelSearchMetadata{Metadata: map[string]any{"next_cursor": "second-page", "sorting": map[string]any{"sort_by": "nights_covered"}}}
		for i := 0; i < n; i++ {
			covered := 13
			id := fmt.Sprint(1220 + i)
			q := models.PriceSource{Provider: "openbnb", Seller: "Airbnb", CheckIn: "2027-02-03", CheckOut: "2027-02-16", Availability: "partial_stay", CoveredRequestedNights: &covered, TotalPrice: 390, NightlyPrice: 30, Currency: "USD"}
			meta.Alternatives = append(meta.Alternatives, models.HotelResult{Name: "Short stay", HotelID: id, HeadlineProvider: "openbnb", Sources: []models.PriceSource{q}, SourceRefs: []models.SourceRef{{Source: "openbnb", Namespace: "airbnb", ID: id}}, SourceDetails: []models.HotelSourceDetails{{Source: "openbnb", RelaxedAmenities: []string{"pool"}}}})
		}
		return &models.HotelSearchResult{Success: true, Count: len(exact), Hotels: slices.Clone(exact), ProviderStatuses: []models.ProviderStatus{{ID: "openbnb", Status: models.StatusCheckedHit}}, SearchMetadata: meta}, nil
	}
}

func TestOpenBNBAlternativeDatesKeepOwnDetailParams(t *testing.T) {
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	old := sourceHotelDetailsFunc
	t.Cleanup(func() { sourceHotelDetailsFunc = old })
	sourceHotelDetailsFunc = func(_ context.Context, source, kind string, p map[string]any) (any, error) {
		if kind == "reviews" {
			return map[string]any{"listingId": "1220", "reviews": []any{}}, nil
		}
		if source != "openbnb" || p["id"] != "1220" || p["check_in"] != "2027-02-03" || p["check_out"] != "2027-02-16" || p["infants"] != 1 || p["pets"] != 2 {
			t.Errorf("wrong lookup %v", p)
		}
		return map[string]any{"listingId": "1220", "listing": map[string]any{"name": "Short stay"}}, nil
	}
	for _, withExact := range []bool{false, true} {
		var exact []models.HotelResult
		if withExact {
			lease := testMonthlyComparison()
			lease.BookingURL = "https://wunderflats.com/en/furnished-apartment/x/abc123"
			lease.SourceRefs = []models.SourceRef{{Source: "wunderflats", URL: lease.BookingURL}}
			exact = []models.HotelResult{{HotelID: "5678", Name: "Full stay", Price: 29, NightlyPrice: 29, TotalPrice: 638, Currency: "USD", PriceBasis: models.PriceBasisRoomNightly, HeadlineProvider: "openbnb", SourceRefs: []models.SourceRef{{Source: "openbnb", ID: "5678"}}, SourceDetails: []models.HotelSourceDetails{{Source: "openbnb", RelaxedAmenities: []string{"wifi"}}}}, lease}
		}
		stubDateAlternatives(t, exact, 1)
		for _, tool := range []string{"search_hotels", "search_accommodations", "search_hotels_with_details"} {
			args := map[string]any{"min_price": 0, "max_price": 10000, "location": "Berlin", "check_in": "2027-02-01", "check_out": "2027-02-23", "sources": []string{"openbnb", "wunderflats"}, "discover_partial_stays": true, "infants": 1, "pets": 2, "compact": false}
			got := callGroundTool(t, tool, args)
			if got.isError {
				t.Fatalf("%s failed: %s", tool, got.errText)
			}
			assertSearchResultUnder200K(t, got)
			assertFullSearchSummary(t, got)
			body := replyBody(t, got)
			info, _ := body["openbnb"].(map[string]any)
			alts, _ := body["date_alternatives"].([]any)
			if info["next_cursor"] != "second-page" || len(alts) != 1 {
				t.Fatalf("%s lost alternatives or cursor %.450v", tool, body)
			}
			alt := alts[0].(map[string]any)
			if alt["total_price"] != 390.0 || alt["covered_requested_nights"] != 13.0 || alt["nights"] != 13.0 || alt["requested_check_out"] != "2027-02-23" || !reflect.DeepEqual(alt["relaxed_amenities"], []any{"pool"}) {
				t.Fatalf("bad alternative %v", alt)
			}
			if body["detail_params"].(map[string]any)["check_out"] != "2027-02-23" {
				t.Fatalf("changed requested stay %v", body["detail_params"])
			}
			if tool == "search_accommodations" {
				expected := len(exact) / 2
				if body["candidate_count"] != float64(expected) || len(rowNames(body, "monthly_alternatives", "hotel_id")) != expected {
					t.Fatalf("changed candidate/lease count %.450v", body)
				}
				if withExact {
					c := body["candidates"].([]any)[0].(map[string]any)
					if !reflect.DeepEqual(c["relaxed_amenities"], []any{"wifi"}) {
						t.Fatalf("relaxation lost: %v", c)
					}
					lease := body["monthly_alternatives"].([]any)[0].(map[string]any)
					if lease["price"] != 660.0 || lease["monthly_option"].(map[string]any)["rental_check_out"] != "2027-03-01" {
						t.Fatalf("wrong rent %v", lease)
					}
				}
			}
			if argString(alt, "detail_id") == "" {
				t.Fatalf("missing short ID: %v", alt)
			}
			for _, lookup := range []map[string]any{{"detail_id": alt["detail_id"]}, {"source_refs": alt["source_refs"], "detail_params": alt["detail_params"]}} {
				getDetailsRequest(t, NewServer(), lookup, "ok")
			}
		}
	}
}

func TestOpenBNBAlternativeBudget(t *testing.T) {
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	stubDateAlternatives(t, budgetHotelFixture(200, 800), 100)
	args := map[string]any{"min_price": 0, "max_price": 10000, "location": "Berlin", "check_in": "2027-02-01", "check_out": "2027-02-23", "discover_partial_stays": true, "compact": true}
	got := callGroundTool(t, "search_hotels", args)
	assertCompactLimits(t, got)
	body := replyBody(t, got)
	alts := compactSectionRows(got.userText, "date_alternatives")
	if len(alts) == 0 || len(compactSectionRows(got.userText, "hotels")) == 0 || body["date_alternatives"] != nil {
		t.Fatal("a whole section was lost")
	}
	for _, item := range alts {
		if item["detail_id"] == "" {
			t.Fatal("missing detail handle")
		}
	}
}
