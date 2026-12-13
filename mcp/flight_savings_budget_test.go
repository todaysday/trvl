package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/batchexec"
	"github.com/MikkoParkkola/trvl/internal/flights"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/providers"
	"github.com/MikkoParkkola/trvl/internal/travelmcp"
)

// Use the registered savings engine and the real Google parser. Redirect
// Google's HTTP requests only, including any extra requests from detectors.
func TestMCPGoogleSavingsDispatch(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("TRVL_PREFETCH", "0")
	leg := make([]any, 23)
	leg[3], leg[6], leg[8], leg[10], leg[11] = "MNL", "CEB", []int{10, 0}, []int{11, 20}, 80
	leg[20], leg[21], leg[22] = []int{2027, 4, 5}, []int{2027, 4, 5}, []any{"PR", "123", nil, "Philippine Airlines"}
	info := make([]any, 13)
	info[2], info[9] = []any{leg}, 80
	fare := []any{info, []any{[]any{nil, 66}, "USD"}, nil, nil, []any{}}
	inner, _ := json.Marshal([]any{nil, nil, []any{[]any{fare}}, nil})
	outer, _ := json.Marshal([]any{[]any{nil, nil, string(inner)}})
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = w.Write(append([]byte(")]}'\n"), outer...))
	}))
	defer srv.Close()

	for _, tc := range []struct {
		name, provider string
		sources        []string
		returnDate     string
		wantCalls      int32
	}{
		{"explicit google source", "", []string{"google_flights"}, "", 1},
		{"native return and both legs", "", []string{"google_flights"}, "2027-04-12", 3},
		{"legacy provider", "google", nil, "", 1},
		{"default", "", nil, "", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := calls.Load()
			client := batchexec.NewTestClient(srv.URL)
			opts := flights.SearchOptions{Sources: tc.sources, ReturnDate: tc.returnDate, Adults: 2, Currency: "USD"}
			opts.SearchOverride = func(ctx context.Context, from, to, date string, got flights.SearchOptions) (*models.FlightSearchResult, error) {
				// For an unrestricted request, keep other providers offline.
				if tc.name != "default" && !slices.Equal(got.Sources, []string{"google_flights"}) {
					t.Fatalf("source selection lost: %v", got.Sources)
				}
				got.Sources, got.SearchOverride = []string{"google_flights"}, nil
				return flights.SearchFlightsWithClient(ctx, client, from, to, date, got)
			}
			ctx := travelmcp.WithGoogleHealth(t.Context())
			result, err := dispatchFlightSearch(ctx, map[string]any{"provider": tc.provider}, "MNL", "CEB", "2027-04-05", opts)
			if err != nil || result == nil || !result.Success || len(result.Flights) < 1 || result.Flights[0].Price != 66 {
				t.Fatalf("missing native fare: %+v %v", result, err)
			}
			if n := calls.Load() - before; n != tc.wantCalls {
				t.Fatalf("expected %d HTTP requests, got %d", tc.wantCalls, n)
			}
		})
	}
	dir, err := providers.HealthLogDir()
	if err != nil {
		t.Fatal(err)
	}
	if h := providers.HealthSummary(dir)["google_flights"]; h.TotalCalls != 6 || h.SuccessCount != 6 {
		t.Fatalf("unexpected native search count: %+v", h)
	}
}
