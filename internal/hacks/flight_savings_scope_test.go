package hacks

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/batchexec"
	"github.com/MikkoParkkola/trvl/internal/flights"
	"github.com/MikkoParkkola/trvl/internal/ground"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/searchctx"
)

func TestExplicitHackSearchSharesScopeAndKeepsFindings(t *testing.T) {
	var calls atomic.Int32
	detector := func(name string) detectFn {
		return func(ctx context.Context, in DetectorInput) []Hack {
			_, err := searchctx.Memo(ctx, "same-flight-query", func(ctx context.Context) (int, error) {
				calls.Add(1)
				_, err := flights.SearchFlights(ctx, in.Origin, in.Destination, in.Date, flights.SearchOptions{SearchOverride: func(_ context.Context, _, _, _ string, opts flights.SearchOptions) (*models.FlightSearchResult, error) {
					if opts.Currency != "USD" || opts.Adults != 3 {
						t.Errorf("lost party or currency: %+v", opts)
					}
					return &models.FlightSearchResult{Success: true}, nil
				}})
				return 1, err
			})
			if err != nil {
				t.Error(err)
			}
			return []Hack{{Type: name, Savings: 30, Currency: "USD"}}
		}
	}
	withDetectors(t, detector("first"), detector("second"))
	rows, complete := DetectAll(context.Background(), DetectorInput{Origin: "HEL", Destination: "AMS", Date: "2027-03-01", Currency: "USD", Passengers: 3})
	if !complete || len(rows) != 2 || calls.Load() != 1 {
		t.Fatalf("complete=%v calls=%d findings=%d", complete, calls.Load(), len(rows))
	}
}

func TestRailFlyComparesAllFaresAfterConversion(t *testing.T) {
	withConvertCurrencyFn(t, func(_ context.Context, p float64, from, to string) (float64, string) {
		if from == "EUR" {
			return 2 * p, to
		}
		return p, from
	})
	withRailFlyFlightSearcher(t, func(_ context.Context, _ *batchexec.Client, from, _, _ string, _ flights.SearchOptions) (*models.FlightSearchResult, error) {
		if from == "AMS" {
			return railFlyFlight(200, "USD"), nil
		}
		res := railFlyFlight(100, "EUR")
		res.Flights = append(res.Flights, models.FlightResult{Price: 120, Currency: "USD"})
		return res, nil
	})
	withRailGroundSearcher(t, func(_ context.Context, _, _, _ string, _ ground.SearchOptions) (*models.GroundSearchResult, error) {
		return &models.GroundSearchResult{Success: true, Routes: []models.GroundRoute{{Provider: "rail", Type: "train", Currency: "USD", Price: 20, PriceProvenance: models.PriceLive}}}, nil
	})
	rows := detectRailFlyArb(context.Background(), "AMS", "BCN", "2027-02-05", "", "USD", ground.SearchOptions{})
	if len(rows) == 0 || rows[0].Savings != 80 || len(rows[0].ConcreteCandidates) != 1 || rows[0].ConcreteCandidates[0].Price != 120 {
		t.Fatalf("lost lower converted fare: %+v", rows)
	}
}
