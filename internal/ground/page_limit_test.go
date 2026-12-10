package ground

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/netguard"
)

func TestTrenitaliaFullRawPageStaysPartial(t *testing.T) {
	var fixture trenitaliaSolutionsResponse
	if err := json.Unmarshal(loadTrenitaliaFixture(t, "trenitalia_solutions.json"), &fixture); err != nil {
		t.Fatal(err)
	}
	locations := loadTrenitaliaFixture(t, "trenitalia_locations.json")
	page := make([]trenitaliaSolutionWrapper, 10)
	page[9] = fixture.Solutions[0]
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "locations/search") {
			_, _ = w.Write(locations)
			return
		}
		_ = json.NewEncoder(w).Encode(trenitaliaSolutionsResponse{Solutions: page})
	}))
	defer server.Close()
	t.Setenv(netguard.AllowLocalEnv, "1")
	host, limiter := trenitaliaHost, trenitaliaLimiter
	t.Cleanup(func() { trenitaliaHost, trenitaliaLimiter = host, limiter })
	trenitaliaHost, trenitaliaLimiter = server.URL, newProviderLimiter(0)
	routes, err := SearchTrenitalia(context.Background(), "Milan", "Rome", "2026-07-15", "EUR")
	results := make(chan providerResult, 1)
	results <- providerResult{name: "trenitalia", routes: routes, err: err}
	close(results)
	got, _, statuses := collectGroundResults(results)
	if len(got) != 1 || len(statuses) != 1 || statuses[0].Status != models.StatusPartial || statuses[0].Reason != groundPageLimit {
		t.Fatalf("routes=%d status=%+v err=%v", len(got), statuses, err)
	}
}
