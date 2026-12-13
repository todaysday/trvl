package flights

import (
	"context"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/batchexec"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/searchctx"
)

// hackComposeTimeout bounds the auto-compose savings engine so a slow detector
// never blocks the naive flight results. The naive search has already returned
// by the time this runs; if the budget is exceeded we simply surface no saving.
const hackComposeTimeout = 12 * time.Second

type existingFareSavingsKey struct{}

// WithExistingFareSavings limits automatic savings to the fares collected
// for the requested itinerary and suppresses speculative date prefetching.
func WithExistingFareSavings(ctx context.Context) context.Context {
	return context.WithValue(ctx, existingFareSavingsKey{}, true)
}

func existingFareSavings(ctx context.Context) bool {
	return ctx.Value(existingFareSavingsKey{}) == true
}

// HackComposeRequest is the route/baseline the savings engine evaluates. It is
// deliberately built from primitives + models types so the flights package does
// not depend on the hacks package (the hacks detectors import flights, so the
// dependency must point one way only).
type HackComposeRequest struct {
	Origin      string
	Destination string
	Date        string
	ReturnDate  string
	Currency    string
	NaivePrice  float64
	CarryOnOnly bool
	Passengers  int
}

// composeHackSaving is the savings-engine seam. It is nil until the hacks package
// wires it via RegisterHackComposer in its init(), which inverts the import cycle
// (hacks imports flights, not the reverse). Tests override it directly.
var composeHackSaving func(ctx context.Context, req HackComposeRequest) *models.HackSaving

// RegisterHackComposer wires the travel-hacks savings engine into flight search.
// Called once from the hacks package init(). Passing nil disables auto-compose.
func RegisterHackComposer(fn func(ctx context.Context, req HackComposeRequest) *models.HackSaving) {
	composeHackSaving = fn
}

// cheapestFlightPrice returns the lowest strictly-positive headline price across
// the naive flights in the comparison currency, or 0 when none are priced.
func cheapestFlightPrice(flights []models.FlightResult, currency string) float64 {
	best := 0.0
	for _, f := range flights {
		if f.Price <= 0 || !strings.EqualFold(f.Currency, currency) {
			continue
		}
		if best == 0 || f.Price < best {
			best = f.Price
		}
	}
	return best
}

// flightHackCurrency picks the currency to report savings in: the explicit
// option currency, else the first priced flight's currency, else EUR.
func flightHackCurrency(flights []models.FlightResult, optCurrency string) string {
	if optCurrency != "" {
		return optCurrency
	}
	for _, f := range flights {
		if f.Price > 0 && f.Currency != "" {
			return f.Currency
		}
	}
	return "EUR"
}

// attachFlightHackSaving runs the savings engine against a completed naive
// search and, when a genuinely cheaper synthesized option exists, attaches the
// single best one to result.HackSaving. The naive Flights are never modified.
//
// It is a no-op when the engine is unwired (composeHackSaving == nil), when
// hacks are opted out (opts.NoHacks), when the search is a nested
// detector-initiated search (re-entrancy guard), when the result is not a
// successful priced search, or when the naive cheapest price is unknown.
func attachFlightHackSaving(ctx context.Context, result *models.FlightSearchResult, origin, destination, date string, opts SearchOptions, inputs ...flightSavingsInput) {
	if composeHackSaving == nil || result == nil || !result.Success {
		return
	}
	if searchctx.SavingsOff(ctx, opts.NoHacks) {
		return
	}
	if googleUnavailable(result.ProviderStatuses) {
		return
	}
	// Composed returns already have both one-way fares. For bounded
	// searches and live adapters compare those without extra requests.
	startPass := searchctx.StartSavingsPass
	if existingFareSavings(ctx) || usedFlightBridge(result.ProviderStatuses) {
		if opts.ReturnDate == "" {
			return
		}
		startPass = searchctx.StartSeededSavingsPass
	}
	opts.defaults()
	currency := flightHackCurrency(result.Flights, opts.Currency)
	naive := cheapestFlightPrice(result.Flights, currency)
	if naive <= 0 {
		return
	}

	req := HackComposeRequest{
		Origin:      origin,
		Destination: destination,
		Date:        date,
		ReturnDate:  opts.ReturnDate,
		Currency:    currency,
		CarryOnOnly: opts.CarryOnBags > 0 && opts.CheckedBags == 0,
		NaivePrice:  naive,
		Passengers:  opts.Adults,
	}

	// Bound the engine and start a savings pass on the bounded context: the
	// detectors' own flight and ground searches see the shared marker, start no
	// pass of their own, and share one memo whose calls run within the budget.
	tctx, cancel := context.WithTimeout(ctx, hackComposeTimeout)
	defer cancel()
	input := flightSavingsInput{client: DefaultClient()}
	if len(inputs) > 0 {
		input = inputs[0]
	}
	scope := flightSavingsScope{client: input.client, origin: origin, destination: destination, date: date, opts: opts}
	hctx := startPass(context.WithValue(tctx, flightSavingsScopeKey{}, scope))
	// The memo owns snapshots. Detectors may finish after the caller has
	// attached savings or started applying display filters to the originals.
	seed := func(from, to, depart string, options SearchOptions, rows *models.FlightSearchResult) {
		if rows == nil || !rows.Success {
			return
		}
		ctx := scope.legContext(hctx, from, to, depart, options)
		key := flightQueryKey(ctx, input.client, from, to, depart, options)
		searchctx.Seed(hctx, key, cloneFlightSearchResult(rows))
	}
	seed(origin, destination, date, opts, result)
	if opts.ReturnDate != "" {
		leg := opts
		leg.ReturnDate, leg.FirstResult = "", false
		seed(origin, destination, date, leg, input.outbound)
		seed(destination, origin, opts.ReturnDate, leg, input.inbound)
	}

	if saving := composeHackSaving(hctx, req); saving != nil {
		result.HackSaving = saving
	}
}

type flightSavingsInput struct {
	client            *batchexec.Client
	outbound, inbound *models.FlightSearchResult
}
