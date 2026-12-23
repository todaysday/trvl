package travelmcp

import (
	"net/url"
	"strings"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestCombinedBudgetScopeAndCache(t *testing.T) {
	req := HotelRequest{Currency: "USD", MinPrice: 80.2, MaxPrice: 120.2, Stars: 4}
	scope, err := combinedFilters(req)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(scope, "price=80-121") || !strings.Contains(scope, "stars=4,5") {
		t.Fatalf("scope %q", scope)
	}
	if _, err := combinedParseOfferFilter(scope); err != nil {
		t.Fatal(err)
	}
	target, err := combinedSearchOptions("https://www.hotelscombined.com/hotels/Berlin-c9109/2027-02-08/2027-02-15/2adults", req)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(target)
	if u.Query().Get("fs") != scope {
		t.Fatalf("target %q", target)
	}
	key := combinedDetailCacheKey(combinedOfferKey{ID: "1", Filters: scope})
	req.MaxPrice = 200
	changed, _ := combinedFilters(req)
	if key == combinedDetailCacheKey(combinedOfferKey{ID: "1", Filters: changed}) {
		t.Fatal("different budgets share cache")
	}
	req.Currency = "EUR"
	scope, _ = combinedFilters(req)
	if strings.Contains(scope, "price=") {
		t.Fatalf("unconverted currency applied: %s", scope)
	}
}

func TestCombinedPublicBudgetPreservesUnverifiedRows(t *testing.T) {
	rows := []models.HotelResult{
		{Name: "Unknown", Price: 90, PriceBasis: models.PriceBasisLeadIn},
		{Name: "Out of range", Price: 200, PriceBasis: models.PriceBasisRoomNightly},
	}
	req := HotelRequest{Currency: "USD", MaxPrice: 100, SeparateUnverified: true}
	if got := combinedFilterRows(rows, req); len(got) != 2 {
		t.Fatalf("public rows lost before central classification: %+v", got)
	}
	req.SeparateUnverified = false
	if got := combinedFilterRows(rows, req); len(got) != 0 {
		t.Fatalf("internal rows escaped filtering: %+v", got)
	}
}
