package flights

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/MikkoParkkola/trvl/internal/batchexec"
	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestMCPGoogleSavingsOneWayAndCLI(t *testing.T) {
	t.Setenv("TRVL_PREFETCH", "0")
	t.Setenv("HOME", t.TempDir())
	client, requests := countingFlightsServer(t)
	opts := SearchOptions{Sources: []string{"google_flights"}, Currency: "EUR", Adults: 2}
	var savings atomic.Int32
	withStubComposer(t, func(context.Context, HackComposeRequest) *models.HackSaving {
		savings.Add(1)
		return nil
	})
	limited := WithExistingFareSavings(t.Context())
	if callerFlagsKey(limited, opts) == callerFlagsKey(t.Context(), opts) {
		t.Fatal("ordinary and limited searches must not share in-flight calls")
	}
	for i, ctx := range []context.Context{limited, t.Context()} {
		res, err := SearchFlightsWithClient(ctx, client, "HEL", "NRT", "2027-02-01", opts)
		if err != nil || res == nil || !res.Success || len(res.Flights) != 1 || res.Flights[0].Provider != "google_flights" || res.Flights[0].Price != 350 {
			t.Fatalf("missing native Google fare: %+v %v", res, err)
		}
		if savings.Load() != int32(i) || (i == 0 && requests.Load() != 1) {
			t.Fatalf("case %d: %d extra savings passes, %d HTTP calls", i, savings.Load(), requests.Load())
		}
	}
}

func TestMCPGoogleSavingsNoPrefetch(t *testing.T) {
	t.Setenv("TRVL_PREFETCH", "1")
	var warmed atomic.Int32
	prev := flightPrefetchFn
	t.Cleanup(func() { flightPrefetchFn = prev })
	flightPrefetchFn = func(context.Context, *batchexec.Client, flightPrefetchTarget, SearchOptions) { warmed.Add(1) }
	synctest.Test(t, func(t *testing.T) {
		opts := SearchOptions{Sources: []string{"google_flights"}}
		maybePrefetchFlights(WithExistingFareSavings(t.Context()), nil, "HEL", "NRT", "2027-02-01", opts)
		synctest.Wait()
		if warmed.Load() != 0 {
			t.Fatal("MCP started a speculative search")
		}
		maybePrefetchFlights(t.Context(), nil, "HEL", "NRT", "2027-02-01", opts)
		synctest.Wait()
		if warmed.Load() != 3 {
			t.Fatalf("CLI prefetch changed, got %d targets", warmed.Load())
		}
	})
}

func TestMCPGoogleSavingsReusesReturnLegs(t *testing.T) {
	client, requests := countingFlightsServer(t)
	const from, to, depart, ret = "HEL", "NRT", "2027-02-01", "2027-02-10"
	opts := SearchOptions{Sources: []string{"google_flights"}, Currency: "EUR", Adults: 2, ReturnDate: ret}
	fare := func(price float64) *models.FlightSearchResult {
		return &models.FlightSearchResult{Success: true, Count: 1, Flights: []models.FlightResult{{Price: price, Currency: "EUR"}}}
	}
	result := fare(300)
	withStubComposer(t, func(ctx context.Context, req HackComposeRequest) *models.HackSaving {
		for _, q := range []struct {
			from, to, date, ret string
			price               float64
		}{{from, to, depart, ret, 300}, {from, to, depart, "", 100}, {to, from, ret, "", 120}} {
			got, err := SearchFlights(ctx, q.from, q.to, q.date, SearchOptions{ReturnDate: q.ret})
			if err != nil || got == nil || len(got.Flights) != 1 || got.Flights[0].Price != q.price {
				t.Fatalf("missing existing fare for %+v: %+v %v", q, got, err)
			}
		}
		if _, err := SearchFlights(ctx, from, to, "2027-02-02", SearchOptions{}); err == nil {
			t.Fatal("a missing date was searched")
		}
		return &models.HackSaving{Price: 220, NaivePrice: req.NaivePrice, Savings: 80}
	})
	attachFlightHackSaving(WithExistingFareSavings(t.Context()), result, from, to, depart, opts,
		flightSavingsInput{client: client, outbound: fare(100), inbound: fare(120)})
	if result.HackSaving == nil || result.HackSaving.Savings != 80 || requests.Load() != 0 {
		t.Fatalf("lost comparison or requested extra fares: %+v, calls %d", result.HackSaving, requests.Load())
	}
}
