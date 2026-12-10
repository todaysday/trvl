package trip

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestOptimizeMultiCity_TwoCities_LiveAPI exercises optimizeRoute with 2 cities,
// which causes the `if used[i] { continue }` branch in the visit closure to run
// during permutation traversal.
// Requires TRVL_TEST_LIVE_INTEGRATIONS=1 (uses live flight price API).
func TestOptimizeMultiCity_TwoCities_LiveAPI(t *testing.T) {
	if os.Getenv("TRVL_TEST_LIVE_INTEGRATIONS") == "" {
		t.Skip("skipping live-API test; set TRVL_TEST_LIVE_INTEGRATIONS=1 to run")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	result, err := OptimizeMultiCity(ctx, "HEL", []string{"AMS", "CDG"}, MultiCityOptions{
		DepartDate: "2026-08-15",
	})
	if err != nil {
		t.Fatalf("OptimizeMultiCity returned error: %v", err)
	}
	if result == nil {
		t.Fatal("expected non-nil result")
	}
	// With 2 cities, there are 2! = 2 permutations.
	if result.Permutations != 2 {
		t.Errorf("Permutations = %d, want 2", result.Permutations)
	}
	if len(result.OptimalOrder) != 2 {
		t.Errorf("OptimalOrder len = %d, want 2", len(result.OptimalOrder))
	}
}

// A failed lookup must never be added to a fare or inflate savings.
func TestOptimizeMultiCity_TwoCities_NoNetworkFallback(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result, err := OptimizeMultiCity(ctx, "HEL", []string{"AMS", "CDG"}, MultiCityOptions{
		DepartDate: "2026-08-15",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Permutations != 2 || result.Success || result.TotalCost != 0 || len(result.Segments) != 0 || result.Error == "" {
		t.Fatalf("fabricated a fare for a cancelled request: %+v", result)
	}
}

func TestOptimizeRouteRejectsMixedAndIncompletePrices(t *testing.T) {
	prices := map[string]float64{"H->A": 1, "A->B": 2, "B->H": 3, "H->B": 80, "B->A": 60, "A->H": 110}
	codes := map[string]string{"H->A": "USD", "A->B": "EUR", "B->H": "USD", "H->B": "USD", "B->A": "USD", "A->H": "USD"}
	for i := 0; i < 2; i++ {
		got := optimizeRoute("H", []string{"A", "B"}, prices, codes)
		if !got.Success || got.TotalCost != 250 || got.WorstCost != 250 || got.Savings != 0 || got.Currency != "USD" {
			t.Fatalf("invalid comparison: %+v", got)
		}
		codes["A->B"] = "USD"
		delete(prices, "A->B")
	}
}
