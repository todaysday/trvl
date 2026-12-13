package mcp

import (
	"context"
	"fmt"
	"strings"

	"github.com/MikkoParkkola/trvl/internal/flights"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/profile"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

// applyFlightProfileHints layers profile-derived defaults onto opts, but only
// for parameters the caller did not set explicitly.
//
// IMPORTANT: PreferredAlliance (and, by the same reasoning, MaxPrice) are
// intentionally NOT auto-applied as hard filters here:
//
//   - Alliances: auto-applying the user's dominant alliance silently disables
//     Kiwi and Skiplagged in the multi-provider merge (their eligibility
//     checks bail when `len(opts.Alliances) > 0`) and over-narrows Google
//     Flights to alliance-only routes. Reverted as part of the
//     merge-zero-results regression (default search returned 0 flights when
//     the user's profile had a preferred alliance set).
//   - MaxPrice: AvgFlightPrice*1.5 is a coarse historical-average ceiling.
//     On a route priced above the user's average (e.g. a long-haul they
//     rarely book), auto-applying it as a hard `flights.SearchOptions.MaxPrice`
//     silently discards the majority of legitimately fetched inventory from
//     every provider except the cheapest one, while provider_statuses still
//     reports those providers "ok" (the filter runs after fetch). It also
//     breaks CLI parity: `cmd/trvl` never applies profile hints. Root cause
//     of the search_flights truncation bug (MCP returned 4 kiwi-only flights
//     instead of the full 106-flight multi-provider set for identical
//     params).
//
// CabinClass is intentionally not auto-applied either. Although it narrows the
// provider query rather than post-filtering results, that query shaping can
// skip economy-only providers and violates CLI/MCP parity for identical
// parameters (MIK-6878). The hint remains available to recommendation layers;
// search_flights only applies an explicit cabin_class argument.
func applyFlightProfileHints(opts flights.SearchOptions, args map[string]any, hints profile.FlightSearchHints) flights.SearchOptions {
	_ = args
	_ = hints
	return opts
}

// A legacy provider is a single-source restriction within the caller's scope.
// Validate it before resolving an implicit origin or contacting any provider.
func bindFlightSelection(ctx context.Context, raw string, selected []string) (context.Context, []string, string, error) {
	ctx, names, err := sources.Bind(ctx, selected, sources.Flights)
	if err != nil {
		return ctx, nil, "", err
	}
	provider := strings.ToLower(strings.TrimSpace(raw))
	if provider == "" || provider == "default" {
		return ctx, names, "", nil
	}
	solo, err := sources.Normalize([]string{provider}, sources.Flights)
	if err != nil || len(solo) != 1 {
		return ctx, nil, "", fmt.Errorf("unsupported provider %q (valid: %s, or default)", raw, strings.Join(sources.Valid(sources.Flights), ", "))
	}
	if !sources.Allows(names, solo[0]) {
		return ctx, nil, "", fmt.Errorf("provider %q conflicts with the requested sources", raw)
	}
	ctx, names, err = sources.Bind(ctx, solo, sources.Flights)
	return ctx, names, solo[0], err
}

func dispatchFlightSearch(ctx context.Context, args map[string]any, origin, dest, date string, opts flights.SearchOptions) (*models.FlightSearchResult, error) {
	ctx, selected, provider, err := bindFlightSelection(ctx, argString(args, "provider"), opts.Sources)
	if err != nil {
		return nil, err
	}
	opts.Sources = selected
	// An ordinary MCP flight request only covers the requested route and
	// dates. Keep explicit detector sweeps and standalone CLI calls separate.
	if sources.Allows(selected, "google_flights") {
		ctx = flights.WithExistingFareSavings(ctx)
	}

	// origin/dest are validated, possibly comma-separated multi-airport lists.
	// Split them so a search spanning >1 airport on either side fans out via
	// SearchMultiAirport (the same path the CLI uses), mirroring its routing.
	origins := flights.ParseAirports(origin)
	dests := flights.ParseAirports(dest)
	if len(origins) == 0 || len(dests) == 0 {
		return nil, fmt.Errorf("origin and destination are required")
	}
	switch provider {
	case "skiplagged":
		if len(origins) != 1 || len(dests) != 1 {
			return nil, fmt.Errorf("provider skiplagged supports exactly one origin and one destination")
		}
		return flights.SearchSkiplagged(ctx, origins[0], dests[0], date, opts)
	case "afklm":
		if len(origins) != 1 || len(dests) != 1 {
			return nil, fmt.Errorf("provider afklm supports exactly one origin and one destination")
		}
		return flights.SearchAFKLM(ctx, origins[0], dests[0], date, opts)
	default:
		if multiAirportRoute(origins, dests) {
			return flights.SearchMultiAirport(ctx, origins, dests, date, opts)
		}
		return flights.SearchFlights(ctx, origins[0], dests[0], date, opts)
	}
}

// multiAirportRoute reports whether a search spans more than one airport on
// either side, in which case it must fan out via SearchMultiAirport rather
// than the single-route SearchFlights path.
func multiAirportRoute(origins, dests []string) bool {
	return len(origins) > 1 || len(dests) > 1
}

// primaryAirport returns the first airport code from a (possibly
// comma-separated multi-airport) origin/destination string. Used to feed the
// single-airport scalar enrichments without misfiring on a comma string.
func primaryAirport(s string) string {
	if i := strings.IndexByte(s, ','); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return strings.TrimSpace(s)
}

func handleSearchDates(ctx context.Context, args map[string]any, elicit ElicitFunc, sampling SamplingFunc, progress ProgressFunc) ([]ContentBlock, interface{}, error) {
	selected, err := sourceArgs(args, sources.Flights)
	if err != nil {
		return nil, nil, err
	}
	ctx, _, err = sources.Bind(ctx, selected, sources.Flights)
	if err != nil {
		return nil, nil, err
	}
	origin, dest, err := validateOriginDest(args)
	if err != nil {
		return nil, nil, err
	}

	startDate := argString(args, "start_date")
	endDate := argString(args, "end_date")
	if startDate == "" || endDate == "" {
		return nil, nil, fmt.Errorf("start_date and end_date are required")
	}

	// Validate date range.
	if err := models.ValidateDateRange(startDate, endDate); err != nil {
		return nil, nil, err
	}

	tripLength := argInt(args, "trip_duration", 0)
	roundTrip := argBool(args, "is_round_trip", false)
	if tripLength < 0 {
		return nil, nil, fmt.Errorf("trip_duration must be zero or positive (got %d)", tripLength)
	}
	if roundTrip && tripLength <= 0 {
		return nil, nil, fmt.Errorf("round-trip date search requires a positive trip_duration (days between outbound and return)")
	}
	// A trip_duration only has meaning for round-trips; honor the intent
	// rather than silently ignoring it on a one-way search.
	if tripLength > 0 {
		roundTrip = true
	}

	adults := argInt(args, "adults", 1)
	if adults < 1 {
		return nil, nil, fmt.Errorf("adults must be positive")
	}
	opts := flights.CalendarSourceOptions{
		CalendarOptions: flights.CalendarOptions{
			FromDate: startDate, ToDate: endDate, TripLength: tripLength, RoundTrip: roundTrip, Adults: adults,
		},
		Cabin: argString(args, "cabin_class"),
	}

	result, err := flights.SearchCalendarSources(ctx, origin, dest, opts)
	if err != nil {
		return nil, nil, err
	}

	summary := fmt.Sprintf("Received %d live calendar prices and %d stored one-way observations from %s to %s (%s to %s). Stored prices are not current availability.",
		result.Count, result.StoredCount, origin, dest, startDate, endDate)
	if !result.Success {
		summary = result.Error
	}
	var best *models.DatePriceResult
	for i := range result.Dates {
		d := &result.Dates[i]
		if d.Price <= 0 || d.Currency == "" {
			continue
		}
		if best != nil && !strings.EqualFold(d.Currency, best.Currency) {
			// A fallback search can span multiple currencies.
			best = nil
			break
		}
		if best == nil || d.Price < best.Price {
			best = d
		}
	}
	if best != nil {
		summary += fmt.Sprintf(" Cheapest: %s %s on %s.", best.Currency, summaryAmount(best.Price, best.Currency), best.Date)
	}

	content, err := buildAnnotatedContentBlocks(summary, result)
	if err != nil {
		return nil, nil, err
	}

	return content, result, nil
}
