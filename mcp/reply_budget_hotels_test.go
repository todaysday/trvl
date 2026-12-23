package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
)

// These contracts cover full rows in structuredContent and compact rows in TSV.
var budgetHotelArgs = map[string]any{"compact": false, "min_price": 0, "max_price": 10000, "location": "Vienna", "check_in": "2027-03-10", "check_out": "2027-03-11"}

// budgetHotel is a hotel row padded to roughly pad bytes, priced in EUR with
// a comparable price so the currency-aware lead-in selection applies.
func budgetHotel(i int, price, rating float64, pad int) models.HotelResult {
	return models.HotelResult{
		Name:            fmt.Sprintf("Hotel %03d", i),
		HotelID:         fmt.Sprintf("h%03d", i),
		Price:           price,
		ComparablePrice: price,
		Currency:        "EUR",
		Rating:          rating,
		Description:     strings.Repeat("d", pad),
	}
}

// budgetHotelFixture returns n hotels sorted cheapest first, rated 7.0, except
// the last (priciest) one, which is the highest rated.
func budgetHotelFixture(n, pad int) []models.HotelResult {
	rows := make([]models.HotelResult, n)
	for i := range rows {
		rows[i] = budgetHotel(i, float64(40+i), 7.0, pad)
	}
	rows[n-1].Rating = 9.9
	return rows
}

func stubHotelSearch(t *testing.T, rows []models.HotelResult) {
	t.Helper()
	orig := searchHotelsFunc
	t.Cleanup(func() { searchHotelsFunc = orig })
	searchHotelsFunc = func(context.Context, string, hotels.HotelSearchOptions) (*models.HotelSearchResult, error) {
		cp := slices.Clone(rows)
		return &models.HotelSearchResult{
			Success: true, Count: len(cp), Hotels: cp,
			ProviderStatuses: []models.ProviderStatus{{ID: "google_hotels", Name: "Google Hotels", Status: "ok", Results: len(cp)}},
		}, nil
	}
}

func mergeArgs(base map[string]any, extra map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func assertFullSearchSummary(t *testing.T, got groundCall) {
	t.Helper()
	if strings.Contains(got.userText, "\n[hotels]") || strings.Contains(got.userText, "\n[offers]") {
		t.Errorf("full mode should expose a summary without card JSON: %q", got.userText)
	}
	assertSearchResultUnder200K(t, got)
}

func assertSearchResultUnder200K(t *testing.T, got groundCall) {
	t.Helper()
	if got.size > 200_000 {
		t.Errorf("full result = %d bytes, want at most 200000", got.size)
	}
}

func TestReplyBudgetSearchHotels(t *testing.T) {
	stubHotelSearch(t, budgetHotelFixture(300, 900))
	for _, via := range []string{"search_hotels", "travel"} {
		t.Run(via, func(t *testing.T) {
			var got groundCall
			if via == "travel" {
				got = callGroundTool(t, "travel", map[string]any{"intent": "search_hotels", "params": budgetHotelArgs})
			} else {
				got = callGroundTool(t, "search_hotels", budgetHotelArgs)
			}
			if got.isError {
				t.Fatalf("isError: %s", got.errText)
			}
			assertSearchResultUnder200K(t, got)
			body := replyBody(t, got)
			if !strings.Contains(got.userText, "search_hotels: count=") {
				t.Fatalf("missing concise summary: %q", got.userText)
			}
			names := rowNames(body, "hotels", "name")
			if len(names) == 0 || len(names) >= 300 {
				t.Fatalf("hotels shown = %d, want a cut between 1 and 299", len(names))
			}
			if c := bodyInt(body, "count"); c != len(names) {
				t.Errorf("count = %d, want the %d rows in this response", c, len(names))
			}
			if names[0] != "Hotel 000" {
				t.Errorf("first hotel = %q, want cheapest Hotel 000", names[0])
			}
			if slices.Contains(names, "Hotel 299") || strings.Contains(got.userText, "Hotel 299") {
				t.Errorf("later highest-rated hotel absent from first page but still mentioned: %q", got.userText)
			}
			assertFullSearchSummary(t, got)
		})
	}
}

// Under sort=rating, the lead-in hotel sits after the first page and must not
// be promoted ahead of earlier results.
func TestReplyBudgetHotelsPinsCurrencyAwareLeadIn(t *testing.T) {
	rows := make([]models.HotelResult, 300)
	for i := range rows {
		rows[i] = budgetHotel(i, 120, 9.9-float64(i)*0.01, 900)
	}
	rows[150].Currency, rows[150].Price, rows[150].ComparablePrice = "KWD", 5, 0
	rows[299].Price, rows[299].ComparablePrice = 25, 25
	stubHotelSearch(t, rows)
	got := callGroundTool(t, "search_hotels", mergeArgs(budgetHotelArgs, map[string]any{"sort": "rating"}))
	if got.isError {
		t.Fatalf("isError: %s", got.errText)
	}
	assertSearchResultUnder200K(t, got)
	names := rowNames(got.structured, "hotels", "name")
	if len(names) == 0 || names[0] != "Hotel 000" || slices.Contains(names, "Hotel 299") {
		t.Errorf("rating order changed on first page: %v", names)
	}
	if strings.Contains(got.userText, "Hotel 299") {
		t.Errorf("absent EUR 25 lead-in hotel still mentioned: %q", got.userText)
	}
}

func TestReplyBudgetHotelsUnderBudgetUnchanged(t *testing.T) {
	stubHotelSearch(t, budgetHotelFixture(5, 200))
	got := callGroundTool(t, "search_hotels", budgetHotelArgs)
	if got.isError {
		t.Fatalf("isError: %s", got.errText)
	}
	if c := bodyInt(got.structured, "count"); c != 5 {
		t.Errorf("count = %d, want 5", c)
	}
	if strings.Contains(got.userText, "Showing") || strings.Contains(got.userText, "50 KB") {
		t.Errorf("under-budget summary changed:\n%s", got.userText)
	}
	// Check both copies with the generated IDs intact. Only the per-call
	// detail ID is absent from the original hotel search fixture.
	assertFullSearchSummary(t, got)
	rows, _ := got.structured["hotels"].([]any)
	for _, item := range rows {
		row, _ := item.(map[string]any)
		delete(row, "detail_id")
	}
	raw, _ := json.Marshal(budgetHotelFixture(5, 200))
	var want any
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(rows, want) {
		t.Errorf("under-budget hotel rows differ from the search result")
	}
}

// TestReplyBudgetHotelsFloor keeps an ordered prefix and leaves later rows on
// continuation pages when only large cards fit.
func TestReplyBudgetHotelsFloor(t *testing.T) {
	stubHotelSearch(t, budgetHotelFixture(300, 20_000))
	got := callGroundTool(t, "search_hotels", budgetHotelArgs)
	if got.isError {
		t.Fatalf("isError: %s", got.errText)
	}
	assertSearchResultUnder200K(t, got)
	names := rowNames(got.structured, "hotels", "name")
	if len(names) == 0 || names[0] != "Hotel 000" || slices.Contains(names, "Hotel 299") {
		t.Errorf("first page is not an ordered prefix: %v", names)
	}
	if argString(replyBody(t, got), "next_page_token") == "" {
		t.Fatal("expected remaining hotels on continuation pages")
	}
}

func TestReplyBudgetHotelsFloorOverBudget(t *testing.T) {
	stubHotelSearch(t, budgetHotelFixture(10, 30_000))
	got := callGroundTool(t, "search_hotels", budgetHotelArgs)
	if got.isError {
		t.Fatalf("paged search failed: %s", got.errText)
	}
	assertSearchResultUnder200K(t, got)
	if argString(replyBody(t, got), "next_page_token") == "" {
		t.Fatal("expected pagination for records exceeding result limit")
	}
}
