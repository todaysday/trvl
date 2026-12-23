package travelmcp

import (
	"context"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestPriceWinPaginationUsesRawOffsetsAndKeepsPriceInversion(t *testing.T) {
	row := func(name string, price int) any {
		return map[string]any{"name": name, "prices": map[string]any{"agoda": map[string]any{"price": price, "currency": "USD"}}}
	}
	a, b, c := row("First", 600), row("Second", 580), row("Third", 590)
	page := func(more bool, rows ...any) any {
		return map[string]any{"sessionId": "s", "status": "completed", "hotels": rows, "hasMore": more}
	}
	fixtureSource(t, "pricewin", map[string]func(map[string]any) any{
		"search_hotels_live": func(args map[string]any) any {
			if _, ok := args["sort"]; ok {
				t.Errorf("invented source sort: %v", args)
			}
			return page(true, a, a)
		},
		"poll_search_results": func(args map[string]any) any {
			if _, ok := args["sort"]; ok {
				t.Errorf("invented poll sort: %v", args)
			}
			switch args["offset"] {
			case float64(2):
				return page(true, a, b)
			case float64(4):
				return page(false, c)
			default:
				t.Errorf("wrong raw offset: %v", args)
				return page(false)
			}
		},
	})
	rows, status := SearchHotels(context.Background(), "pricewin", hotelRequest())
	if status.Status != models.StatusOK || len(rows) < 3 {
		t.Fatalf("lost pages: %d %+v", len(rows), status)
	}
	seen := map[string]bool{}
	for _, row := range rows {
		seen[row.Name] = true
	}
	if !seen["First"] || !seen["Second"] || !seen["Third"] {
		t.Fatalf("lost inverted prices: %+v", rows)
	}
}
