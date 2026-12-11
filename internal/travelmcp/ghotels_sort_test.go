package travelmcp

import (
	"context"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestGHotelsSortBeforeDiscoveryLimit(t *testing.T) {
	for _, tc := range []struct{ sort, order, want string }{
		{"nightly_price", "asc", "LOWEST_PRICE"},
		{"total_price", "", "LOWEST_PRICE"},
		{"total_price", "desc", "RELEVANCE"},
		{"expensive", "", "RELEVANCE"},
		{"rating", "desc", "HIGHEST_RATING"},
		{"rating", "asc", "RELEVANCE"},
		{"review_count", "", "MOST_REVIEWED"},
		{"review_count", "asc", "RELEVANCE"},
	} {
		t.Run(tc.sort+"_"+tc.order, func(t *testing.T) {
			fixtureSource(t, "ghotels", map[string]func(map[string]any) any{
				"search_hotels": func(args map[string]any) any {
					if args["sort_by"] != tc.want || args["hotelName"] != nil || args["area"] != nil {
						t.Errorf("want %s and no PriceWin filters, got %v", tc.want, args)
					}
					return map[string]any{"results": []any{}}
				},
			})
			req := hotelRequest()
			req.Sort, req.SortOrder = tc.sort, tc.order
			req.HotelName, req.Area = "Name", "Area"
			_, status := SearchHotels(context.Background(), "ghotels", req)
			if status.Status != models.StatusOK {
				t.Fatalf("search failed: %+v", status)
			}
		})
	}
}
