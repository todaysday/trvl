package hacks

import (
	"context"
	"sync"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/searchctx"
)

func TestPlanNestedRTQuotesActualTicketDatesOnce(t *testing.T) {
	type ticket struct{ from, to, date, back string }
	const d1, d2, d3, d4 = "2026-06-01", "2026-06-04", "2026-06-12", "2026-06-15"
	quotes := map[ticket]float64{
		{"A", "B", d1, d2}: 290, {"A", "B", d3, d4}: 310,
		{"A", "B", d1, ""}: 180, {"B", "A", d2, ""}: 160,
		{"A", "B", d3, ""}: 185, {"B", "A", d4, ""}: 180,
		{"A", "B", d1, d4}: 230, {"B", "A", d2, d3}: 100,
	}
	var mu sync.Mutex
	seen := make(map[ticket]int)
	price := func(ctx context.Context, from, to, date, back string) float64 {
		if !searchctx.InSavingsPass(ctx) {
			t.Error("quotes missing shared search memo")
		}
		q := ticket{from, to, date, back}
		mu.Lock()
		defer mu.Unlock()
		seen[q]++
		if quotes[q] == 0 || seen[q] > 1 {
			t.Errorf("unexpected or repeated quote %+v", q)
		}
		return quotes[q]
	}
	got := PlanNestedRT(t.Context(), "A", "B", d1, d2, d3, d4, price, 2)
	if len(seen) != len(quotes) || len(got) != 2 || got[0].Kind != PairingNestedFromB || got[0].Cost != 330 || got[0].SavingsEUR != 270 || got[0].SavingsPct != 45 || got[1].Kind != PairingNestedFromA || got[1].Cost != 575 {
		t.Fatalf("unexpected quotes %+v or rank %+v", seen, got)
	}
}

func TestPlanNestedRTRejectsOverlappingVisits(t *testing.T) {
	price := func(context.Context, string, string, string, string) float64 {
		t.Error("invalid visits should not query providers")
		return 1
	}
	if got := PlanNestedRT(t.Context(), "A", "B", "2026-06-01", "2026-06-09", "2026-06-04", "2026-06-15", price, 0); got != nil {
		t.Fatalf("overlapping visits returned %+v", got)
	}
}

func TestPlanNestedRTRequiresRealOuterQuote(t *testing.T) {
	w1, w2 := canonicalWindows()
	w1.OuterRoundTripFromA = 0
	w2.LegFromAToB = 0
	got := EnumerateAndRank(w1, w2, 0)
	if len(got) != 1 || got[0].Kind != PairingNaive || got[0].Cost != 600 || got[0].SavingsEUR != 0 {
		t.Fatalf("incomplete ticket used: %+v", got)
	}
}
