package mcp

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/ground"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
	"github.com/MikkoParkkola/trvl/internal/transfer"
	"github.com/MikkoParkkola/trvl/internal/trip"
	"github.com/MikkoParkkola/trvl/internal/weather"
)

var searchGroundByNameFunc = ground.SearchByName

// searchAirportTransfersFunc is a seam so tests can stub the airport search.
var searchAirportTransfersFunc = trip.SearchAirportTransfers

func searchGroundTool() ToolDef {
	return ToolDef{
		Name:        "search_ground",
		Title:       "Ground Transport Search",
		Description: "Search bus, train, and ferry connections between cities. Uses API-first providers across Europe, with browser/curl-assisted fallbacks disabled unless explicitly enabled.",
		InputSchema: InputSchema{
			Type: "object",
			Properties: map[string]Property{
				"from":                    {Type: "string", Description: "Departure city name (e.g. Prague, Helsinki, Vienna)"},
				"to":                      {Type: "string", Description: "Arrival city name"},
				"return_date":             {Type: "string", Description: "Return date for a round-trip (ISO calendar date, same format as date); omit for one-way. Outbound and inbound routes are tagged with a direction field."},
				"date":                    {Type: "string", Description: "Departure date (YYYY-MM-DD)"},
				"currency":                {Type: "string", Description: "Price currency (default: EUR)"},
				"type":                    {Type: "string", Description: "Transport mode, e.g. bus, train, ferry or mixed. Omit for all modes."},
				"sort":                    {Type: "string", Description: "Order each direction before the display limit. price (cheapest) ranks comparable fares first, duration (fastest) ranks faster services first, departure and arrival sort known instants first, then unresolved local clocks. total_cost sorts party fares plus known transfer_costs, with incomplete totals last. Omit for live fares first with coverage across modes."},
				"max_price":               {Type: "number", Description: "Maximum per-person fare excluding transfers. Unknown units or currency conversion appear in budget_unverified, outside the matches. Zero means no limit."},
				"fare_class":              {Type: "string", Description: "Exact carrier fare class label, case insensitive, e.g. CABIN FOR 2. This alone does not establish exclusive use."},
				"private_cabin_for_two":   {Type: "boolean", Description: "Require an explicitly private two-person cabin for adults=2. Check cabin_unverified separately for 12Go cabins lacking proof of exclusive occupancy."},
				"depart_after":            {Type: "string", Description: "Inclusive departure station clock HH:MM. With depart_before, windows may wrap midnight."},
				"depart_before":           {Type: "string", Description: "Inclusive latest local departure HH:MM."},
				"arrive_after":            {Type: "string", Description: "Inclusive arrival station clock HH:MM. With arrive_before, windows may wrap midnight."},
				"arrive_before":           {Type: "string", Description: "Inclusive latest local arrival HH:MM, including next-day arrivals."},
				"from_timezone":           {Type: "string", Description: "Origin IANA zone, e.g. Asia/Manila. Applied to origin departure and return arrival."},
				"to_timezone":             {Type: "string", Description: "Destination IANA zone. Applied to arrival and return departure."},
				"transfer_costs":          {Type: "object", Description: "Known combined access and onward transfer costs for the whole group, per direction in the search currency, keyed by route provider. Example {\"12go\":12,\"inbound:12go\":15}. Explicit zero means no cost. Omitted costs remain unknown."},
				"provider":                {Type: "string", Description: "Comma-separated acquisition sources. Each provider must be in the sources selection when supplied. Accepted names include " + strings.Join(ground.ValidProviderNames(), ", ")},
				"allow_browser_fallbacks": {Type: "boolean", Description: "Allow browser/curl/cookie-assisted provider fallbacks (default: false)"},
			},
			Required: []string{"from", "to", "date"},
		},
		OutputSchema: groundSearchOutputSchema(),
		Annotations: &ToolAnnotations{
			Title:          "Ground Transport Search",
			ReadOnlyHint:   true,
			OpenWorldHint:  true,
			IdempotentHint: true,
		},
	}
}

func groundSearchOutputSchema() interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"success":                 schemaBool(),
			"count":                   schemaIntDesc("Routes returned in this response (the tool shows up to 20 per direction, fewer when the result would pass 50 KB)."),
			"total_count":             schemaIntDesc("Routes found before the cap; narrow with type, provider or max_price to see the rest."),
			"routes":                  groundRoutesOutputSchema(),
			"budget_unverified":       groundRoutesOutputSchema(),
			"budget_unverified_count": schemaIntDesc("Quoted routes with uncertain units or exchange rate. Outside matched route counts and ranked offers."),
			"cabin_unverified":        groundRoutesOutputSchema(),
			"cabin_unverified_count":  schemaIntDesc("Two-person 12Go cabins without confirmed exclusive occupancy before display limits. Excluded from matches and budget_unverified."),
			"hidden_by_type":          schemaObject(),
			"alternative_dates": schemaArrayDesc("Calendar minima on other dates. Excluded from routes and counts.", map[string]any{
				"type": "object", "properties": map[string]any{
					"provider": schemaString(), "date": schemaString(), "direction": schemaString(), "price": schemaNum(), "currency": schemaString(), "booking_url": schemaString(),
				},
			}),
			"error": schemaString(),
			"provider_statuses": schemaArrayDesc("Per-provider outcome. reason is blocked, rate_limited, unavailable, dns, network, timeout or other when a provider did not answer, so a blocked provider is not mistaken for an empty search.", map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"id":      schemaString(),
					"name":    schemaString(),
					"status":  schemaString(),
					"results": schemaInt(),
					"error":   schemaString(),
					"reason":  schemaString(),
				},
			}),
		},
		"required": []string{"success", "count"},
	}
}

// groundPriceProvenanceSchema mirrors models.PriceProvenance.
func groundPriceProvenanceSchema() map[string]interface{} {
	return map[string]interface{}{
		"type":        "string",
		"enum":        []string{string(models.PriceLive), string(models.PriceEstimated), string(models.PriceUnavailable)},
		"description": "live is a quoted fare; estimated is a static or distance-based figure; unavailable means no fare.",
	}
}

func groundRoutesOutputSchema() interface{} {
	return schemaArray(map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"provider":            schemaString(),
			"type":                schemaString(),
			"direction":           schemaString(),
			"price":               schemaFare(),
			"price_max":           schemaNum(),
			"currency":            schemaString(),
			"price_provenance":    groundPriceProvenanceSchema(),
			"arrival_day_offset":  schemaIntDesc("Nonzero difference between local arrival and departure calendar dates."),
			"timezone_unresolved": schemaBoolDesc("At least one local timestamp lacks a usable zone. Unresolved times sort separately."),
			"route_cost": map[string]any{"type": "object", "properties": map[string]any{
				"currency": schemaString(), "adults": schemaInt(), "party_fare": schemaNumDesc("Derived from the selected per-person fare. Check source units, inventory and price provenance."),
				"transfer_cost": schemaNumDesc("Caller-supplied transfer costs for the group."), "total_with_transfers": schemaNumDesc("Party fare plus supplied transfer amounts. Absent if either is unknown."),
			}},
			"fare_date": schemaStringDesc("Calendar minimum for this day. A timetable does not confirm a fare for a specific departure."),
			"sources": schemaArrayDesc("Original provider amounts, units and fare terms. A single source is omitted only when it repeats the route.", map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"provider": schemaString(), "seller": schemaString(), "rate_id": schemaString(),
					"price_basis": schemaStringDesc("group_total, per_person, per_cabin or unverified. Unverified amounts are excluded from ranking and budget checks."),
					"passengers":  schemaInt(), "cabin": schemaStringDesc("private_for_two only on explicit private occupancy evidence."), "class": schemaString(), "seats_left": schemaInt(), "warnings": schemaStringArray(),
					"ground_legs": schemaArray(schemaObject()), "segment_sources": schemaArray(schemaObject()),
					"matches_request": schemaBool(), "comparable_price": schemaNum(), "comparable_currency": schemaString(),
					"price":            schemaFare(),
					"currency":         schemaString(),
					"price_provenance": groundPriceProvenanceSchema(),
					"booking_url":      schemaString(),
				},
			}),
			"duration_minutes":  schemaInt(),
			"transfers":         schemaInt(),
			"transfers_unknown": schemaBoolDesc("True when the provider sent no change data: transfers is then 0 for not known, not for direct."),
			"amenities":         schemaStringArray(),
			"seats_left":        schemaInt(),
			"booking_url":       schemaString(),
			"comparable_price":  schemaNumDesc("Price in the search currency, used for ranking; absent when it could not be converted."),
			"cheapest_source":   schemaString(),
			"savings":           schemaNumDesc("How much the cheapest source undercuts the next one."),
			"departure":         groundStopSchema(),
			"arrival":           groundStopSchema(),
			"legs": schemaArrayDesc("Segments of the journey; search_ground omits them when a single leg only repeats the route, and omits a leg city the route or the previous leg already names.", map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"service_number":   schemaString(),
					"type":             schemaString(),
					"provider":         schemaString(),
					"departure":        groundStopSchema(),
					"arrival":          groundStopSchema(),
					"duration_minutes": schemaInt(),
					"amenities":        schemaStringArray(),
				},
			}),
			"confidence": map[string]interface{}{
				"type":        "object",
				"description": "How likely the headline price is bookable as shown.",
				"properties": map[string]interface{}{
					"label":   schemaStringDesc("high, medium, low or unrated"),
					"score":   schemaNumDesc("0 to 1; absent when unrated"),
					"basis":   schemaString(),
					"signals": schemaStringArray(),
				},
			},
			"sea_state": map[string]interface{}{
				"type":        "object",
				"description": "Forecast sea state for ferry routes.",
				"properties": map[string]interface{}{
					"wave_height_m":  schemaNum(),
					"swell_height_m": schemaNum(),
					"label":          schemaStringDesc("calm, moderate or rough"),
				},
			},
		},
	})
}

func groundStopSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"id": schemaString(), "id_namespace": schemaString(),
			"city":    schemaString(),
			"station": schemaString(),
			"time":    schemaStringDesc("ISO 8601 local time"),
		},
	}
}

func searchAirportTransfersTool() ToolDef {
	return ToolDef{
		Name:        "search_airport_transfers",
		Title:       "Airport Transfer Search",
		Description: "Search airport-to-hotel or airport-to-city ground transport. Lists exact airport routing first, adds taxi fare estimates, then broader city-level providers.",
		InputSchema: InputSchema{
			Type: "object",
			Properties: map[string]Property{
				"airport_code": {Type: "string", Description: "Arrival airport IATA code (e.g. CDG, LHR, FCO)"},
				"destination":  {Type: "string", Description: "Hotel, address, district, or city destination"},
				"date":         {Type: "string", Description: "Travel date (YYYY-MM-DD)"},
				"arrival_time": {Type: "string", Description: "Only include routes departing at or after this local time (HH:MM)"},
				"currency":     {Type: "string", Description: "Price currency (default: EUR)"},
				"type":         {Type: "string", Description: "Filter: bus, train, taxi, tram, metro, mixed, or empty for all"},
				"max_price":    {Type: "number", Description: "Maximum price filter (0 = no limit)"},
				"provider":     {Type: "string", Description: "Restrict to provider: transitous, taxi, flixbus, regiojet, eurostar, db, sncf, trainline"},
			},
			Required: []string{"airport_code", "destination", "date"},
		},
		OutputSchema: airportTransferOutputSchema(),
		Annotations: &ToolAnnotations{
			Title:          "Airport Transfer Search",
			ReadOnlyHint:   true,
			OpenWorldHint:  true,
			IdempotentHint: true,
		},
	}
}

func airportTransferOutputSchema() interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"success":          schemaBool(),
			"airport_code":     schemaString(),
			"airport":          schemaString(),
			"airport_city":     schemaString(),
			"destination":      schemaString(),
			"destination_city": schemaString(),
			"date":             schemaString(),
			"arrival_time":     schemaString(),
			"count":            schemaInt(),
			"budget_omitted":   budgetOmittedSchema(),
			"exact_matches":    schemaInt(),
			"city_matches":     schemaInt(),
			"routes":           groundRoutesOutputSchema(),
			"error":            schemaString(),
		},
		"required": []string{"success", "airport_code", "airport", "airport_city", "destination", "date", "count", "exact_matches", "city_matches"},
	}
}

func handleSearchGround(ctx context.Context, args map[string]any, elicit ElicitFunc, sampling SamplingFunc, progress ProgressFunc) ([]ContentBlock, interface{}, error) {
	selected, err := sourceArgs(args, sources.Ground)
	if err != nil {
		return nil, nil, err
	}
	ctx, err = withRequestSources(ctx, args)
	if err != nil {
		return nil, nil, err
	}

	from := models.ResolveLocationName(argString(args, "from"))
	to := models.ResolveLocationName(argString(args, "to"))
	date := argString(args, "date")

	if from == "" || to == "" || date == "" {
		return nil, nil, fmt.Errorf("from, to, and date are required")
	}

	order := strings.ToLower(strings.TrimSpace(argString(args, "sort")))
	switch order {
	case "", "price", "cheapest", "duration", "fastest", "departure", "arrival", "total_cost":
	default:
		return nil, nil, fmt.Errorf("unsupported ground sort %q", order)
	}
	display, err := parseGroundDisplayOptions(args)
	if err != nil {
		return nil, nil, err
	}
	if order == "total_cost" && len(display.transfers) == 0 {
		return nil, nil, fmt.Errorf("sort=total_cost requires transfer_costs")
	}
	opts := ground.SearchOptions{
		// The savings pass cannot verify station windows or compare caller-
		// supplied transfers across its alternate itineraries.
		NoHacks:               display.depart != (groundWindow{}) || display.arrive != (groundWindow{}) || len(display.transfers) > 0,
		FareClass:             strings.TrimSpace(argString(args, "fare_class")),
		PrivateCabinForTwo:    argBool(args, "private_cabin_for_two", false),
		Sources:               selected,
		Adults:                argInt(args, "adults", 1),
		Currency:              argString(args, "currency"),
		ReturnDate:            argString(args, "return_date"),
		MaxPrice:              argFloat(args, "max_price", 0),
		Type:                  argString(args, "type"),
		AllowBrowserFallbacks: argBool(args, "allow_browser_fallbacks", false),
	}
	if p := argString(args, "provider"); p != "" {
		opts.Providers = strings.Split(p, ",")
	}

	// Explicit `type` arg is still respected as a hard filter (see
	// filterGroundRoutes). We deliberately do NOT seed opts.Type from
	// profile.GroundHints (or profile.Load) here. A profile-derived
	// preferred mode must not become a hard filter that silently drops
	// other modes (bus/train/ferry) the user never explicitly excluded.
	// Same silent-truncation class as flights #453 (and the prior hotel
	// HotelHints.MaxPrice seeding). After this change both CLI and MCP
	// show all modes unless the caller passes `type`/`--type` explicitly.
	// Profile mode-preference as a soft ranking signal remains future work.

	result, err := searchGroundByNameFunc(ctx, from, to, date, opts)
	if err != nil {
		if result == nil || len(result.ProviderStatuses) == 0 {
			return nil, nil, toolExecutionError("Ground transport search", err)
		}
		if result.Error == "" {
			result.Error = err.Error()
		}
	}

	result.Routes = display.filter(result.Routes)
	result.BudgetUnverified = display.filter(result.BudgetUnverified)
	result.CabinUnverified = display.filter(result.CabinUnverified)
	if opts.NoHacks {
		result.HackSaving = nil
	}
	if display.depart != (groundWindow{}) || display.arrive != (groundWindow{}) {
		result.AlternativeDates = nil
		result.Count = len(result.Routes)
		result.Success = result.Count > 0
	}
	if !result.Success && len(result.BudgetUnverified) == 0 && len(result.CabinUnverified) == 0 {
		result.Completeness = models.ComputeCompleteness(result.ProviderStatuses)
		if result.Error != "" {
			if len(result.ProviderStatuses) == 0 {
				return nil, nil, toolResultError("Ground transport search", result.Error)
			}
			result.Routes = arrayRoutes(result.Routes)
			message := fmt.Sprintf("Ground transport search could not be verified: %s", result.Error)
			if details := models.ProviderFailureLines(result.ProviderStatuses); details != "" {
				message += "\n" + details
			}
			if note := result.Completeness.IncompleteNote(); note != "" {
				message += "\n\n" + note
			}
			content, buildErr := buildAnnotatedContentBlocks(message, result)
			return content, result, buildErr
		}
		// Evidence guard: only claim a definitive "no routes" when every relevant
		// provider was actually reached. If some timed out / rate-limited / failed,
		// absence is not established — say so instead of lying (mirrors flights).
		msg := fmt.Sprintf("No ground routes found from %s to %s on %s", from, to, date)
		if !result.Completeness.MayClaimExhaustive() {
			msg = fmt.Sprintf("No ground routes returned from %s to %s on %s yet. %s",
				from, to, date, result.Completeness.IncompleteNote())
		}
		if display.depart != (groundWindow{}) || display.arrive != (groundWindow{}) || opts.FareClass != "" || opts.PrivateCabinForTwo {
			msg = fmt.Sprintf("No returned ground offers confirm all requested filters from %s to %s on %s. %s", from, to, date, result.Completeness.IncompleteNote())
		}
		result.Routes = arrayRoutes(result.Routes)
		return []ContentBlock{{Type: "text", Text: msg}}, result, nil
	}

	// Presentation order is local. All sorts share the same full provider
	// search, and sorting a private slice cannot change another caller's view.
	if order != "" {
		result.Routes = slices.Clone(result.Routes)
		display.sort(result.Routes, order)
		result.BudgetUnverified = slices.Clone(result.BudgetUnverified)
		display.sort(result.BudgetUnverified, order)
		result.CabinUnverified = slices.Clone(result.CabinUnverified)
		display.sort(result.CabinUnverified, order)
	}
	// Best-effort, free sea-state enrichment for ferry legs only. Never blocks
	// the core result: failures and missing coordinates leave routes unchanged.
	enrichFerrySeaState(ctx, result.Routes)

	// Best-effort destination intelligence for the arrival city on the default
	// ground search path: weather, safety, holidays, currency, country facts
	// inline, with no extra switch. Silent degrade — never blocks the search.
	if len(result.Routes) != 0 || len(result.BudgetUnverified) != 0 {
		result.Destination = enrichDestination(ctx, to, models.DateRange{CheckIn: date, CheckOut: opts.ReturnDate})
	}

	// trvl sizes the result itself (no limit knob): the best-ranked rows per
	// direction, then fewer while the reply would pass the shared budget.
	total := len(result.Routes)
	captureSellers(ctx, result.Routes, result.BudgetUnverified, result.CabinUnverified)
	for _, section := range []struct {
		name string
		rows []models.GroundRoute
	}{{"routes", result.Routes}, {"budget_unverified", result.BudgetUnverified}, {"cabin_unverified", result.CabinUnverified}} {
		if c, ok := ctx.Value(captureKey{}).(*searchCapture); ok && len(section.rows) > 0 {
			c.lists = append(c.lists, searchList{section.name, len(section.rows), func() any {
				rows := make([]groundRouteOut, len(section.rows))
				for i, r := range section.rows {
					rows[i] = display.compact(r)
				}
				return rows
			}})
		}
	}
	found, dirs := groundDirectionCounts(result.Routes)
	ranked := capGroundDisplay(result.Routes, groundRowsPerDirection, order == "")
	combined := append(ranked, capGroundDisplay(result.BudgetUnverified, groundRowsPerDirection, order == "")...)
	firstCabin := len(combined)
	combined = append(combined, capGroundDisplay(result.CabinUnverified, groundRowsPerDirection, order == "")...)
	dropRoute := func(rows []models.GroundRoute) ([]models.GroundRoute, bool) {
		if len(rows) <= 1 {
			return rows, false
		}
		// Shrink the last nonempty section first, preserving matches.
		for _, start := range []int{firstCabin, len(ranked), 0} {
			if len(rows) > start {
				return append(rows[:start], dropGroundDisplayRow(rows[start:], order == "")...), true
			}
		}
		return rows, false
	}
	return fitSearchReply(combined, dropRoute, func(all []models.GroundRoute, trimmed bool) (string, any) {
		n := min(len(all), len(ranked))
		shown := all[:n]
		// A copy per probe: fitReply builds several candidate replies.
		view := *result
		view.Count = len(shown)
		resp := groundSearchResponse{GroundSearchResult: &view, TotalCount: total, Routes: make([]groundRouteOut, 0, len(shown))}
		resp.UnverifiedCount = len(result.BudgetUnverified)
		resp.CabinUnverifiedCount = len(result.CabinUnverified)
		cabinStart := min(firstCabin, len(all))
		for _, r := range all[n:cabinStart] {
			resp.Unverified = append(resp.Unverified, display.compact(r))
		}
		for _, r := range all[cabinStart:] {
			resp.CabinUnverified = append(resp.CabinUnverified, display.compact(r))
		}
		if len(shown) < total {
			resp.HiddenByType = map[string]int{}
			for _, r := range result.Routes {
				resp.HiddenByType[r.Type]++
			}
			for _, r := range shown {
				resp.HiddenByType[r.Type]--
				if resp.HiddenByType[r.Type] == 0 {
					delete(resp.HiddenByType, r.Type)
				}
			}
		}
		for _, r := range shown {
			resp.Routes = append(resp.Routes, display.compact(r))
		}
		summary := buildGroundRouteSummary(
			fmt.Sprintf("Found %d ground routes from %s to %s on %s", total, from, to, date),
			shown, len(shown),
		)
		if len(shown) < total {
			shownBy, _ := groundDirectionCounts(shown)
			parts := make([]string, 0, len(dirs))
			for _, d := range dirs {
				label := d
				if label == "" {
					label = "routes"
				}
				parts = append(parts, fmt.Sprintf("%d of %d %s", shownBy[d], found[d], label))
			}
			var hidden []string
			for mode, n := range resp.HiddenByType {
				hidden = append(hidden, fmt.Sprintf("%s %d", mode, n))
			}
			slices.Sort(hidden)
			summary += "\n\nShowing " + strings.Join(parts, ", ") + ". Hidden by type (" + strings.Join(hidden, ", ") + "). Narrow with type, provider or max_price."
			if trimmed {
				summary += " Fewer rows fit the 50 KB result budget."
			}
		}
		if resp.UnverifiedCount > 0 {
			if total == 0 {
				summary = "No fare was confirmed within the budget."
			}
			summary += fmt.Sprintf("\n\nShowing %d of %d additional routes in budget_unverified. Their fare units or conversion could not be confirmed.", len(resp.Unverified), resp.UnverifiedCount)
		}
		if resp.CabinUnverifiedCount > 0 {
			if total == 0 && resp.UnverifiedCount == 0 {
				summary = "No returned offer confirmed a private cabin for two with the requested filters."
			}
			summary += fmt.Sprintf("\n\nShowing %d of %d alternatives in cabin_unverified. Confirm exclusive occupancy with the operator.", len(resp.CabinUnverified), resp.CabinUnverifiedCount)
		}
		// Partial-failure caveat: some providers returned routes but others timed
		// out / failed, so this set is not exhaustive — say so rather than imply the
		// cheapest shown is the cheapest available.
		if note := result.Completeness.IncompleteNote(); note != "" {
			summary += "\n\n" + note
		}
		if len(view.AlternativeDates) > 0 {
			summary += fmt.Sprintf("\n\nSee alternative_dates for %d separate calendar suggestions.", len(view.AlternativeDates))
		}
		return summary, resp
	})
}

// groundRowsPerDirection caps each direction of a search_ground result.
const groundRowsPerDirection = 20

// groundDirectionCounts counts routes per direction ("" for one-way) and
// lists the directions in first-seen order.
func groundDirectionCounts(routes []models.GroundRoute) (map[string]int, []string) {
	counts := map[string]int{}
	var order []string
	for _, r := range routes {
		if counts[r.Direction] == 0 {
			order = append(order, r.Direction)
		}
		counts[r.Direction]++
	}
	return counts, order
}

// Reserve the first row of each available mode per direction and fill
// remaining slots by rank. A second pass preserves the original ordering.
func capGroundRoutes(routes []models.GroundRoute, n int) []models.GroundRoute {
	return capGroundDisplay(routes, n, true)
}

func capGroundDisplay(routes []models.GroundRoute, n int, preserveModes bool) []models.GroundRoute {
	if n <= 0 {
		return nil
	}
	first := map[[2]string]int{}
	kept := map[string]int{}
	for i, r := range routes {
		k := [2]string{r.Direction, r.Type}
		if _, ok := first[k]; preserveModes && !ok && kept[r.Direction] < n {
			first[k] = i
			kept[r.Direction]++
		}
	}
	out := make([]models.GroundRoute, 0, min(len(routes), 2*n))
	for i, r := range routes {
		if idx, ok := first[[2]string{r.Direction, r.Type}]; ok && i == idx {
			out = append(out, r)
		} else if kept[r.Direction] < n {
			kept[r.Direction]++
			out = append(out, r)
		}
	}
	return out
}

// While fitting the byte budget, keep directions balanced and drop an
// additional row of a mode before dropping its only remaining example.
func dropLowestRankedGroundRoute(routes []models.GroundRoute) []models.GroundRoute {
	return dropGroundDisplayRow(routes, true)
}

func dropGroundDisplayRow(routes []models.GroundRoute, preserveModes bool) []models.GroundRoute {
	counts, order := groundDirectionCounts(routes)
	longest := order[0]
	for _, d := range order {
		if counts[d] > counts[longest] {
			longest = d
		}
	}
	byType := map[string]int{}
	for _, r := range routes {
		if r.Direction == longest {
			byType[r.Type]++
		}
	}
	drop := -1
	for i := len(routes) - 1; i >= 0; i-- {
		if routes[i].Direction != longest {
			continue
		}
		if drop < 0 {
			drop = i
		}
		if !preserveModes || byType[routes[i].Type] > 1 {
			drop = i
			break
		}
	}
	return slices.Delete(routes, drop, drop+1)
}

func handleSearchAirportTransfers(ctx context.Context, args map[string]any, elicit ElicitFunc, sampling SamplingFunc, progress ProgressFunc) ([]ContentBlock, interface{}, error) {
	input := trip.AirportTransferInput{
		AirportCode: argString(args, "airport_code"),
		Destination: argString(args, "destination"),
		Date:        argString(args, "date"),
		ArrivalTime: argString(args, "arrival_time"),
		Currency:    argString(args, "currency"),
		MaxPrice:    argFloat(args, "max_price", 0),
		Type:        argString(args, "type"),
	}
	if p := argString(args, "provider"); p != "" {
		input.Providers = strings.Split(p, ",")
	}
	if input.AirportCode == "" || input.Destination == "" || input.Date == "" {
		return nil, nil, fmt.Errorf("airport_code, destination, and date are required")
	}

	result, err := searchAirportTransfersFunc(ctx, input)
	if err != nil {
		return nil, nil, err
	}
	result.Routes = arrayRoutes(result.Routes)
	if !result.Success {
		msg := fmt.Sprintf("No airport transfer routes found from %s to %s on %s", result.Airport, result.Destination, result.Date)
		if result.Error != "" {
			msg += ": " + result.Error
		}
		return []ContentBlock{{Type: "text", Text: msg}}, result, nil
	}

	// Rows are indices into result.Routes. The cheapest and the fastest route
	// are pinned, so the comparison's cheapest and fastest labels are the
	// same as for the full list; the match counts and the rest of the
	// comparison describe the routes listed.
	total := len(result.Routes)
	idx := make([]int, total)
	for i := range idx {
		idx[i] = i
	}
	cheapestAt, fastestAt := transferPicks(result.Routes)
	pinned := func(i int) bool { return i == cheapestAt || i == fastestAt }
	return fitReply(idx, dropTail(pinned), func(rows []int, trimmed bool) (string, any) {
		view := *result
		view.Routes = make([]models.GroundRoute, len(rows))
		view.ExactMatches = 0
		for j, i := range rows {
			view.Routes[j] = result.Routes[i]
			if i < result.ExactMatches {
				view.ExactMatches++
			}
		}
		view.Count, view.CityMatches = len(rows), len(rows)-view.ExactMatches
		shown := view.Routes
		summary := buildGroundRouteSummary(
			fmt.Sprintf("Found %d airport transfer routes from %s to %s on %s", result.Count, result.Airport, result.Destination, result.Date),
			shown, 10,
		)
		if trimmed {
			summary += budgetNote(len(shown), total, "routes", "type, provider or max_price") +
				" The match counts and the comparison cover the routes listed; the cheapest and fastest routes are always among them."
		}
		if result.ArrivalTime != "" {
			summary += fmt.Sprintf("\n\nFiltered to departures at or after %s.", result.ArrivalTime)
		}
		if view.CityMatches > 0 {
			summary += fmt.Sprintf("\n\nExact airport matches are listed first (%d exact, %d broader city).", view.ExactMatches, view.CityMatches)
		}
		if groundRoutesHaveProvider(shown, "taxi") {
			summary += "\n\nTaxi fares are estimates based on route distance and typical local tariffs."
		}

		// Door-to-door comparison card (Option C): enrich the raw routes into a
		// choosable set of modes with time/price/pros/cons/grounded steps and
		// cheapest/fastest/best-value/luggage labels. Additive + backward-compatible.
		comparison := transfer.BuildOptions(shown, result.AirportCode, result.Airport, result.Destination)
		if len(comparison.Options) > 1 {
			summary += "\n\nCompare modes and choose what suits you — see cheapest / fastest / best-value / most-luggage-friendly in the structured 'comparison'."
		}
		return summary, airportTransferResponse{AirportTransferResult: &view, Comparison: comparison, BudgetOmitted: total - len(shown)}
	})
}

// transferPicks returns the indices of the routes behind the comparison's
// cheapest and fastest labels: the first lowest positive price and the first
// shortest positive duration (transfer.BuildOptions copies both from the
// route), or -1.
func transferPicks(routes []models.GroundRoute) (cheapest, fastest int) {
	cheapest, fastest = -1, -1
	for i, r := range routes {
		if r.Price > 0 && (cheapest < 0 || r.Price < routes[cheapest].Price) {
			cheapest = i
		}
		if r.Duration > 0 && (fastest < 0 || r.Duration < routes[fastest].Duration) {
			fastest = i
		}
	}
	return cheapest, fastest
}

// airportTransferResponse extends the legacy AirportTransferResult with the
// door-to-door comparison card. The embedded pointer promotes all original
// JSON fields, so existing consumers are unaffected; `comparison` is additive.
type airportTransferResponse struct {
	*trip.AirportTransferResult
	Comparison models.TransferComparison `json:"comparison"`
	// BudgetOmitted counts routes the 50 KB reply budget left out.
	BudgetOmitted int `json:"budget_omitted,omitempty"`
}

// enrichFerrySeaState attaches a coarse Open-Meteo Marine sea-state forecast to
// ferry routes only. It is context-gated and silent-failure: non-ferry routes
// are skipped, and a missing departure port or a failed/timed-out marine lookup
// leaves the route unchanged. Ports are geocoded at most once per call.
func enrichFerrySeaState(ctx context.Context, routes []models.GroundRoute) {
	// Short, bounded budget so the enrichment can never stall the response.
	enrichCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()

	cache := make(map[string]*models.SeaState)
	for i := range routes {
		if routes[i].Type != "ferry" {
			continue
		}
		port := strings.TrimSpace(routes[i].Departure.City)
		if port == "" {
			port = strings.TrimSpace(routes[i].Departure.Station)
		}
		if port == "" {
			continue
		}

		if cached, ok := cache[port]; ok {
			routes[i].SeaState = cached
			continue
		}

		state, err := weather.SeaStateForCity(enrichCtx, port)
		if err != nil {
			cache[port] = nil // negative-cache so we don't retry the same port
			continue
		}
		s := state
		cache[port] = &s
		routes[i].SeaState = &s
	}
}

// arrayRoutes makes the route fields the shared route schema declares as
// arrays serialize as [] instead of null (the taxi row sets no legs). Only
// routes and legs need it: amenities and sources are omitempty and drop out.
func arrayRoutes(routes []models.GroundRoute) []models.GroundRoute {
	if routes == nil {
		return []models.GroundRoute{}
	}
	for i := range routes {
		if routes[i].Legs == nil {
			routes[i].Legs = []models.GroundLeg{}
		}
	}
	return routes
}

func groundRoutesHaveProvider(routes []models.GroundRoute, provider string) bool {
	for _, route := range routes {
		if strings.EqualFold(route.Provider, provider) {
			return true
		}
	}
	return false
}

func buildGroundRouteSummary(header string, routes []models.GroundRoute, maxRows int) string {
	var sb strings.Builder
	sb.WriteString(header)
	sb.WriteString(":\n\n")

	limit := min(len(routes), maxRows)
	// A round trip lists outbound then inbound rows; a header before each
	// direction keeps inbound rows from reading as more outbound options.
	prevDir := ""
	for i, r := range routes[:limit] {
		if r.Direction != "" && r.Direction != prevDir {
			if i > 0 {
				sb.WriteString("\n")
			}
			sb.WriteString(strings.ToUpper(r.Direction[:1]) + r.Direction[1:] + ":\n")
		}
		prevDir = r.Direction
		price := groundPriceLabel(r)
		dur := fmt.Sprintf("%dh%02dm", r.Duration/60, r.Duration%60)
		transfers := "direct"
		if r.Transfers > 0 {
			transfers = fmt.Sprintf("%d transfers", r.Transfers)
		}
		if r.TransfersUnknown {
			transfers = "transfers unknown"
		}

		depTime := safeTimeSlice(r.Departure.Time)
		arrTime := safeTimeSlice(r.Arrival.Time)
		if days := groundDayOffset(r); days != 0 {
			arrTime += fmt.Sprintf(" (%+dd)", days)
		}

		_, _ = fmt.Fprintf(&sb, "%d. **%s** %s | %s | %s | %s %s→%s",
			i+1, price, r.Type, dur, transfers, r.Provider, depTime, arrTime)

		if r.SeatsLeft != nil && *r.SeatsLeft <= 10 {
			_, _ = fmt.Fprintf(&sb, " | %d seats left", *r.SeatsLeft)
		}
		if len(r.Amenities) > 0 {
			_, _ = fmt.Fprintf(&sb, " | %s", strings.Join(r.Amenities, ", "))
		}
		sb.WriteString("\n")
	}
	if len(routes) > limit {
		_, _ = fmt.Fprintf(&sb, "\n... and %d more routes", len(routes)-limit)
	}
	return sb.String()
}

// groundPriceLabel marks a price the way the CLI table does (estimatedPrice in
// cmd/trvl/ground.go): only a live fare reads as a plain price, any other
// priced route is an estimate, and a route without a fare never shows a number.
func groundPriceLabel(r models.GroundRoute) string {
	if r.FareDate != "" && r.Price > 0 && r.PriceProvenance != models.PriceUnavailable {
		return fmt.Sprintf("%s %s (daily minimum)", r.Currency, fixedSummaryAmount(r.Price, r.Currency))
	}
	switch {
	case r.Price <= 0 || r.PriceProvenance == models.PriceUnavailable:
		return "price unavailable"
	case r.PriceProvenance == models.PriceLive:
		if r.PriceMax > 0 && r.PriceMax != r.Price {
			return fmt.Sprintf("%s %s-%s", r.Currency, fixedSummaryAmount(r.Price, r.Currency), fixedSummaryAmount(r.PriceMax, r.Currency))
		}
		return fmt.Sprintf("%s %s", r.Currency, fixedSummaryAmount(r.Price, r.Currency))
	}
	symbols := map[string]string{"EUR": "€", "GBP": "£", "USD": "$"}
	if sym, ok := symbols[strings.ToUpper(r.Currency)]; ok {
		return fmt.Sprintf("~%s%s (est.)", sym, summaryAmount(r.Price, r.Currency))
	}
	return fmt.Sprintf("~%s %s (est.)", r.Currency, summaryAmount(r.Price, r.Currency))
}

// safeTimeSlice extracts HH:MM from an ISO 8601 timestamp, or returns the raw string.
func safeTimeSlice(t string) string {
	if len(t) >= 16 {
		return t[11:16]
	}
	return t
}

// groundSearchResponse is the search_ground payload: the search result with
// its routes capped and compacted. Routes shadows the embedded field, so the
// rest of GroundSearchResult keeps its JSON shape.
type groundSearchResponse struct {
	*models.GroundSearchResult
	Routes               []groundRouteOut `json:"routes"`
	TotalCount           int              `json:"total_count"`
	HiddenByType         map[string]int   `json:"hidden_by_type,omitempty"`
	Unverified           []groundRouteOut `json:"budget_unverified,omitempty"`
	UnverifiedCount      int              `json:"budget_unverified_count,omitempty"`
	CabinUnverified      []groundRouteOut `json:"cabin_unverified,omitempty"`
	CabinUnverifiedCount int              `json:"cabin_unverified_count,omitempty"`
}

// groundRouteOut drops what repeats the route: legs that add nothing, leg
// cities already known, and confidence fields the label already carries.
type groundRouteOut struct {
	models.GroundRoute
	ArrivalDayOffset   int                  `json:"arrival_day_offset,omitempty"`
	TimezoneUnresolved bool                 `json:"timezone_unresolved,omitempty"`
	RouteCost          *groundRouteCost     `json:"route_cost,omitempty"`
	Legs               []groundLegOut       `json:"legs,omitempty"`
	Confidence         *groundConfidenceOut `json:"confidence,omitempty"`
}

type groundLegOut struct {
	models.GroundLeg
	Departure groundStopOut `json:"departure"`
	Arrival   groundStopOut `json:"arrival"`
}

// groundStopOut is models.GroundStop with an omittable city.
type groundStopOut struct {
	ID          string `json:"id,omitempty"`
	IDNamespace string `json:"id_namespace,omitempty"`
	City        string `json:"city,omitempty"`
	Station     string `json:"station,omitempty"`
	Time        string `json:"time"`
}

type groundConfidenceOut struct {
	Score   float64  `json:"score,omitempty"`
	Label   string   `json:"label"`
	Basis   string   `json:"basis"`
	Signals []string `json:"signals,omitempty"`
}

func compactGroundRoute(r models.GroundRoute) groundRouteOut {
	if len(r.Sources) == 1 && len(r.SourceRefs) == 0 {
		q := r.Sources[0]
		if len(q.SourceRefs) == 0 && q.Provider == r.Provider && q.Currency == r.Currency && q.Price == r.Price &&
			q.PriceBasis == "" && q.Seller == "" && q.RateID == "" && q.Class == "" && q.Cabin == "" &&
			q.Passengers == nil && q.Seat == "" && q.MatchesRequest == nil && q.Refundable == nil && q.CancellationPolicy == "" &&
			len(q.SegmentSources) == 0 && len(q.Warnings) == 0 && (q.BookingURL == "" || q.BookingURL == r.BookingURL) {
			r.Sources = nil
		}
	}
	out := groundRouteOut{GroundRoute: r}
	if c := r.Confidence; c != nil {
		out.Confidence = &groundConfidenceOut{Score: c.Score, Label: c.Label, Basis: c.Basis, Signals: c.Signals}
	}
	if len(r.Legs) == 1 {
		l := r.Legs[0]
		if l.ServiceNumber == "" && l.Type == r.Type && l.Provider == r.Provider && l.Departure == r.Departure && l.Arrival == r.Arrival {
			return out
		}
	}
	prevArrival := ""
	for _, l := range r.Legs {
		known := func(city string) bool {
			return city == r.Departure.City || city == r.Arrival.City || city == prevArrival
		}
		leg := groundLegOut{GroundLeg: l, Departure: groundStopOut(l.Departure), Arrival: groundStopOut(l.Arrival)}
		if known(l.Departure.City) {
			leg.Departure.City = ""
		}
		if known(l.Arrival.City) {
			leg.Arrival.City = ""
		}
		prevArrival = l.Arrival.City
		out.Legs = append(out.Legs, leg)
	}
	return out
}
