package flights

import (
	"cmp"
	"context"
	"fmt"

	"github.com/MikkoParkkola/trvl/internal/batchexec"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/searchctx"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

// SearchFlightsWithClient is like SearchFlights but accepts a pre-built client,
// useful for reusing connections across multiple requests.
//
// Inside a running savings pass many detectors ask the same query: it runs
// once per pass and each caller gets its own deep copy. A test override or
// hook replaces the search itself, so it is never memoized.
func SearchFlightsWithClient(ctx context.Context, client *batchexec.Client, origin, destination, date string, opts SearchOptions) (*models.FlightSearchResult, error) {
	if scope, ok := ctx.Value(flightSavingsScopeKey{}).(flightSavingsScope); ok {
		opts = scope.inherit(opts)
		ctx = scope.legContext(ctx, origin, destination, date, opts)
		if client == DefaultClient() {
			client = scope.client
		}
	}
	opts.Currency = cmp.Or(opts.Currency, sources.RequestCurrency(ctx))
	var sourceErr error
	ctx, opts.Sources, sourceErr = sources.Bind(ctx, opts.Sources, sources.Flights)
	if sourceErr != nil {
		return nil, sourceErr
	}
	if !searchctx.InSavingsPass(ctx) || opts.SearchOverride != nil || opts.afklmNewProvider != nil || opts.afklmTestFlights != nil {
		return searchFlightsWithClient(ctx, client, origin, destination, date, opts)
	}
	res, err := searchctx.Memo(ctx, flightQueryKey(ctx, client, origin, destination, date, opts), func(passCtx context.Context) (*models.FlightSearchResult, error) {
		return searchFlightsWithClient(withCallerFlags(ctx, passCtx), client, origin, destination, date, opts)
	})
	return cloneFlightSearchResult(res), err
}

type flightSavingsScopeKey struct{}

// StartDetectorPass runs a standalone detector sweep under one memo. A sweep
// attached to an existing search already has its original scope and seeds.
func StartDetectorPass(ctx context.Context, opts SearchOptions) context.Context {
	if searchctx.InSavingsPass(ctx) {
		return ctx
	}
	opts.defaults()
	scope := flightSavingsScope{client: DefaultClient(), opts: opts}
	return searchctx.StartSavingsPass(context.WithValue(ctx, flightSavingsScopeKey{}, scope))
}

// Detectors specify the alternate route and dates. Keep the original party,
// fare constraints and provider scope for every missing-product lookup.
type flightSavingsScope struct {
	client                    *batchexec.Client
	origin, destination, date string
	opts                      SearchOptions
}

func (s flightSavingsScope) inherit(o SearchOptions) SearchOptions {
	base := s.opts
	o.Adults = cmp.Or(o.Adults, base.Adults)
	o.CabinClass = cmp.Or(o.CabinClass, base.CabinClass)
	o.Currency = cmp.Or(o.Currency, base.Currency)
	o.CarryOnBags = cmp.Or(o.CarryOnBags, base.CarryOnBags)
	o.CheckedBags = cmp.Or(o.CheckedBags, base.CheckedBags)
	o.RequireCheckedBag = o.RequireCheckedBag || base.RequireCheckedBag
	o.ExcludeBasic = o.ExcludeBasic || base.ExcludeBasic
	o.LessEmissions = o.LessEmissions || base.LessEmissions
	o.MaxPrice = cmp.Or(o.MaxPrice, base.MaxPrice)
	o.MaxDuration = cmp.Or(o.MaxDuration, base.MaxDuration)
	o.MaxStops = cmp.Or(o.MaxStops, base.MaxStops)
	o.DepartAfter = cmp.Or(o.DepartAfter, base.DepartAfter)
	o.DepartBefore = cmp.Or(o.DepartBefore, base.DepartBefore)
	o.DepartureFlexDays = cmp.Or(o.DepartureFlexDays, base.DepartureFlexDays)
	o.ReturnFlexDays = cmp.Or(o.ReturnFlexDays, base.ReturnFlexDays)
	o.SortBy = cmp.Or(o.SortBy, base.SortBy)
	o.FirstResult = o.FirstResult || (base.FirstResult && (base.ReturnDate == "" || o.ReturnDate != ""))
	o.suppressAFKLM = o.suppressAFKLM || base.suppressAFKLM
	o.Stealth = o.Stealth || base.Stealth
	if o.Airlines == nil {
		o.Airlines = base.Airlines
	}
	if o.Alliances == nil {
		o.Alliances = base.Alliances
	}
	if o.Sources == nil {
		o.Sources = base.Sources
	}
	if o.SuppressedHacks == nil {
		o.SuppressedHacks = base.SuppressedHacks
	}
	return o
}

// Mirror the composer's one-way provider policy only for the original legs.
// Other routes and explicitly narrowed source sets keep their own policy.
func (s flightSavingsScope) legContext(ctx context.Context, from, to, date string, opts SearchOptions) context.Context {
	if s.opts.ReturnDate != "" && opts.ReturnDate == "" && sources.Key(opts.Sources) == sources.Key(s.opts.Sources) &&
		((from == s.origin && to == s.destination && date == s.date) ||
			(from == s.destination && to == s.origin && date == s.opts.ReturnDate)) {
		return disableSkiplaggedOneWay(ctx)
	}
	return ctx
}

// withCallerFlags carries the per-call flags a shared search reads from the
// caller's context onto the pass context it runs under.
func withCallerFlags(caller, passCtx context.Context) context.Context {
	passCtx = sources.CopyTo(passCtx, caller)
	if skiplaggedOneWayDisabled(caller) {
		passCtx = disableSkiplaggedOneWay(passCtx)
	}
	if prefetchDisabled(caller) {
		passCtx = context.WithValue(passCtx, prefetchCtxKey{}, struct{}{})
	}
	return passCtx
}

// flightQueryKey is the full query: flightSearchKey plus every option it
// leaves out, the caller's context flags, and the client whose transport the
// search uses. The shared in-flight call and the savings-pass memo both key on
// it, so they can never disagree about which searches are the same.
func flightQueryKey(ctx context.Context, client *batchexec.Client, origin, destination, date string, opts SearchOptions) string {
	opts.defaults()
	return fmt.Sprintf("%s%s|%p|%d|%d|%v|%v|%s|%v|%s|%s",
		flightSearchKey(origin, destination, date, opts), callerFlagsKey(ctx, opts), client,
		opts.DepartureFlexDays, opts.ReturnFlexDays, opts.FirstResult, opts.NoHacks,
		canonicalStringSlice(opts.SuppressedHacks), opts.Stealth, opts.wizzHost, opts.transaviaHost,
	)
}

// callerFlagsKey is the part of a query that lives in the caller's context:
// whether the search attaches savings, and whether a round-trip leg skips
// one-way Skiplagged or a prefetch spawned it. Searches that differ in any of
// these never share an in-flight call or a memo entry.
func callerFlagsKey(ctx context.Context, opts SearchOptions) string {
	return fmt.Sprintf("|savingsoff=%v|skip1w=%v|prefetch=%v|existingfares=%v",
		searchctx.SavingsOff(ctx, opts.NoHacks), skiplaggedOneWayDisabled(ctx), prefetchDisabled(ctx), existingFareSavings(ctx))
}
