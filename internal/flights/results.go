package flights

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/baggage"
	"github.com/MikkoParkkola/trvl/internal/batchexec"
	"github.com/MikkoParkkola/trvl/internal/models"
)

// currencyConverter converts amount from one currency to another, returning the
// converted amount and the resulting currency code. Injected for testability so
// the default offline test suite never hits the network.
type currencyConverter func(ctx context.Context, amount float64, from, to string) (float64, string)

// normalizeFlightCurrencies rewrites each flight's Price into the target currency
// so downstream resolution and ranking compare like with like. Conversion is
// best-effort: a flight is left unchanged if conversion fails or rates are
// unavailable. A no-op when target is empty or conv is nil.
func normalizeFlightCurrencies(ctx context.Context, flights []models.FlightResult, target string, conv currencyConverter) {
	if target == "" || conv == nil {
		return
	}
	for i := range flights {
		f := &flights[i]
		models.EnsureFlightSourceQuotes(f)
		for j := range f.Sources {
			quote := &f.Sources[j]
			quote.ComparablePrice, quote.ComparableCurrency = 0, ""
			if quote.Price <= 0 || quote.Currency == "" {
				continue
			}
			if strings.EqualFold(quote.Currency, target) {
				quote.ComparablePrice, quote.ComparableCurrency = quote.Price, target
			} else if value, currency := conv(ctx, quote.Price, quote.Currency, target); strings.EqualFold(currency, target) && value > 0 {
				quote.ComparablePrice, quote.ComparableCurrency = value, target
			}
		}
		if f.Price <= 0 || f.Currency == "" || f.Currency == target {
			continue
		}
		amt, cur := conv(ctx, f.Price, f.Currency, target)
		if cur == target && amt > 0 {
			f.Price = amt
			f.Currency = target
		}
	}
}

const flightTimeLayout = "2006-01-02T15:04"

func mergeFlightResults(googleFlights, kiwiFlights, skiplaggedFlights []models.FlightResult, opts SearchOptions, extra ...[]models.FlightResult) []models.FlightResult {
	merged := make([]models.FlightResult, 0, len(googleFlights)+len(kiwiFlights)+len(skiplaggedFlights))
	merged = append(merged, googleFlights...)
	merged = append(merged, kiwiFlights...)
	merged = append(merged, skiplaggedFlights...)
	for _, ex := range extra {
		merged = append(merged, ex...)
	}
	// Collapse the same physical itinerary returned by multiple providers into
	// one result carrying every provider as a PriceSource (cheapest headline).
	merged = models.ResolveFlightSources(merged)
	merged = filterFlightResults(merged, opts)
	// Carry-on-baseline comparable price (base fare + unavoidable carry-on fee on
	// overhead-only LCCs) so ranking is not fooled by bare LCC fares. FF benefits
	// + checked-bag preference refine this at the MCP layer (user profile).
	applyComparableBaseline(merged)
	SortFlightResults(merged, opts.SortBy, opts.Currency)
	return merged
}

// applyComparableBaseline sets ComparablePrice for each flight using the
// no-status, carry-on-only all-in cost. Deterministic, no network/prefs.
func applyComparableBaseline(flights []models.FlightResult) {
	for i := range flights {
		f := &flights[i]
		if len(f.Legs) == 0 || f.Price <= 0 {
			continue
		}
		code := f.Legs[0].AirlineCode
		if code == "" {
			continue
		}
		allIn, breakdown := baggage.AllInCost(f.Price, code, false, true, nil)
		if allIn > f.Price {
			f.ComparablePrice = allIn
			f.ComparableBreakdown = breakdown
		}
	}
}

func filterFlightResults(flights []models.FlightResult, opts SearchOptions) []models.FlightResult {
	if len(flights) == 0 {
		return nil
	}

	filtered := make([]models.FlightResult, 0, len(flights))
	for _, f := range flights {
		if len(f.Sources) > 0 && (opts.RequireCheckedBag || opts.MaxPrice > 0) {
			// Matching belongs to an individual offer. A cheaper fare without
			// the requested bag stays in Sources but cannot supply the price.
			f = f.Clone()
			matched := false
			for i := range f.Sources {
				quote := &f.Sources[i]
				ok := quote.MatchesRequest == nil || *quote.MatchesRequest
				if opts.RequireCheckedBag {
					ok = ok && flightSourceIncludesCheckedBag(*quote)
				}
				if opts.MaxPrice > 0 {
					price, currency, priced := models.FlightSourcePrice(*quote)
					want := opts.Currency
					if want == "" {
						want = f.Currency
					}
					ok = ok && priced && (want == "" || strings.EqualFold(currency, want)) && price <= float64(opts.MaxPrice)
				}
				quote.MatchesRequest = &ok
				matched = matched || ok
			}
			if !matched {
				continue
			}
			f = models.ResolveFlightSources([]models.FlightResult{f})[0]
		} else {
			// Direct native callers without nested offers retain the original
			// filter behavior, including unknown-price results.
			if opts.MaxPrice > 0 && f.Price > float64(opts.MaxPrice) {
				continue
			}
			if opts.RequireCheckedBag && (f.CheckedBagsIncluded == nil || *f.CheckedBagsIncluded < 1) {
				continue
			}
		}
		if opts.MaxDuration > 0 && f.Duration > opts.MaxDuration {
			continue
		}
		if opts.MaxStops == models.NonStop && f.Stops > 0 {
			continue
		}
		if opts.MaxStops == models.OneStop && f.Stops > 1 {
			continue
		}
		if !flightDepartsWithinWindow(f, opts.DepartAfter, opts.DepartBefore) {
			continue
		}
		filtered = append(filtered, f)
	}

	if len(opts.Airlines) > 0 {
		filtered = filterFlightsByAirline(filtered, opts.Airlines)
	}
	if len(opts.Alliances) > 0 {
		filtered = filterFlightsByAlliance(filtered, opts.Alliances)
	}

	return filtered
}

func flightSourceIncludesCheckedBag(source models.PriceSource) bool {
	if source.CheckedBagsIncluded != nil {
		return *source.CheckedBagsIncluded >= 1
	}
	if len(source.FlightLegs) > 0 {
		for _, leg := range source.FlightLegs {
			if leg.CheckedBagIncluded == nil || !*leg.CheckedBagIncluded {
				return false
			}
		}
		return true
	}
	if len(source.SegmentSources) > 0 {
		for _, segment := range source.SegmentSources {
			if !flightSourceIncludesCheckedBag(segment) {
				return false
			}
		}
		return true
	}
	return false
}

func filterFlightsByAirline(flights []models.FlightResult, airlines []string) []models.FlightResult {
	if len(flights) == 0 {
		return nil
	}

	want := make(map[string]bool, len(airlines))
	for _, airline := range airlines {
		code := strings.TrimSpace(strings.ToUpper(airline))
		if code != "" {
			want[code] = true
		}
	}
	if len(want) == 0 {
		return flights
	}

	filtered := flights[:0]
	for _, f := range flights {
		matched := false
		for _, leg := range f.Legs {
			if want[strings.ToUpper(leg.AirlineCode)] {
				matched = true
				break
			}
		}
		if matched {
			filtered = append(filtered, f)
		}
	}
	return filtered
}

func flightDepartsWithinWindow(f models.FlightResult, after, before string) bool {
	if after == "" && before == "" {
		return true
	}
	if len(f.Legs) == 0 || len(f.Legs[0].DepartureTime) < len("2006-01-02T15:04") {
		return false
	}

	clock := f.Legs[0].DepartureTime[len("2006-01-02T"):len(flightTimeLayout)]
	if after != "" && clock < after {
		return false
	}
	if before != "" && clock > before {
		return false
	}
	return true
}

func sortFlightResults(flights []models.FlightResult, sortBy models.SortBy) {
	SortFlightResults(flights, sortBy, "")
}

// SortFlightResults ranks the final eligible fares, including any candidates
// added by post-search policies. Failed FX conversions stay in separate groups.
func SortFlightResults(rows []models.FlightResult, order models.SortBy, currency string) {
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if cmp := rankFlight(a).compare(rankFlight(b), order, currency); cmp != 0 {
			return cmp < 0
		}
		if cmp := strings.Compare(flightSortKey(a), flightSortKey(b)); cmp != 0 {
			return cmp < 0
		}
		return a.Provider < b.Provider
	})
}

type flightRank struct {
	price              float64
	currency           string
	duration           int
	departure, arrival time.Time
}

func rankFlight(f models.FlightResult) flightRank {
	return flightRank{f.PriceForRanking(), f.Currency, f.Duration, flightDeparture(f), flightArrival(f)}
}

func (a flightRank) compare(b flightRank, order models.SortBy, target string) int {
	var cmp int
	switch order {
	case models.SortDuration:
		cmp = compareFlightPrices(float64(a.duration), float64(b.duration))
	case models.SortDepartureTime:
		cmp = compareFlightTimes(a.departure, b.departure)
	case models.SortArrivalTime:
		cmp = compareFlightTimes(a.arrival, b.arrival)
	}
	if cmp != 0 {
		return cmp
	}
	if (a.price > 0) != (b.price > 0) {
		return compareFlightPrices(a.price, b.price)
	}
	if a.price > 0 && !strings.EqualFold(a.currency, b.currency) {
		switch {
		case a.currency == "":
			return 1
		case b.currency == "":
			return -1
		case strings.EqualFold(a.currency, target):
			return -1
		case strings.EqualFold(b.currency, target):
			return 1
		default:
			return strings.Compare(strings.ToUpper(a.currency), strings.ToUpper(b.currency))
		}
	}
	if a.currency != "" && b.currency != "" {
		if cmp = compareFlightPrices(a.price, b.price); cmp != 0 {
			return cmp
		}
	}
	if order == models.SortCheapest {
		return 0
	}
	if cmp = compareFlightPrices(float64(a.duration), float64(b.duration)); cmp != 0 {
		return cmp
	}
	return compareFlightTimes(a.departure, b.departure)
}

// LowestFareIndex returns a comparable base fare or -1. Without an explicit
// target a mixed-currency set has no single cheapest result.
func LowestFareIndex(rows []models.FlightResult, target string) int {
	best := -1
	for i, f := range rows {
		if f.Price <= 0 || f.Currency == "" || target != "" && !strings.EqualFold(f.Currency, target) {
			continue
		}
		if best >= 0 && !strings.EqualFold(rows[best].Currency, f.Currency) {
			return -1
		}
		if best < 0 || rows[best].Price > f.Price {
			best = i
		}
	}
	return best
}

// compareFlightPrices orders two ranking prices ascending (cheapest first),
// EXCEPT that a non-positive price (<= 0) always sorts AFTER any real positive
// price. A price-less fare — e.g. a native Google round-trip whose total is only
// revealed at booking, which arrives with Price 0 — must never be treated as the
// cheapest (EUR 0) and outrank genuinely-priced results. Such fares are still
// retained (they carry a "price selected at booking" note); they just rank last
// among themselves rather than first overall. Two non-positive prices compare
// equal so the remaining tiebreakers (duration, departure, route) still apply.
func compareFlightPrices(left, right float64) int {
	leftReal := left > 0
	rightReal := right > 0
	switch {
	case leftReal && !rightReal:
		return -1
	case !leftReal && rightReal:
		return 1
	case !leftReal && !rightReal:
		return 0
	case left < right:
		return -1
	case left > right:
		return 1
	default:
		return 0
	}
}

func compareFlightTimes(left, right time.Time) int {
	switch {
	case left.IsZero() && right.IsZero():
		return 0
	case left.IsZero():
		return 1
	case right.IsZero():
		return -1
	case left.Before(right):
		return -1
	case left.After(right):
		return 1
	default:
		return 0
	}
}

func flightDeparture(f models.FlightResult) time.Time {
	if len(f.Legs) == 0 {
		return time.Time{}
	}
	return scheduledTime(f.Legs[0].DepartureTime)
}

func flightArrival(f models.FlightResult) time.Time {
	if len(f.Legs) == 0 {
		return time.Time{}
	}
	return scheduledTime(f.Legs[len(f.Legs)-1].ArrivalTime)
}

// Flight schedules are local to the airport. Keep the displayed clock time
// consistent when one provider supplies an offset and another omits it.
func scheduledTime(s string) time.Time {
	if len(s) >= len(flightTimeLayout) && (s[10] == 'T' || s[10] == ' ') {
		n := len(flightTimeLayout)
		if len(s) >= 19 && s[n] == ':' {
			n = 19
		}
		s = s[:n]
	}
	t, _ := models.ParseTemporal(s)
	return t
}

func flightSortKey(f models.FlightResult) string {
	if len(f.Legs) == 0 {
		return ""
	}

	parts := []string{f.Legs[0].DepartureAirport.Code}
	for _, leg := range f.Legs {
		parts = append(parts, leg.ArrivalAirport.Code)
	}
	return strings.Join(parts, "->")
}

func flightSearchCurrency(result *models.FlightSearchResult) string {
	if result != nil {
		for _, f := range result.Flights {
			if f.Currency != "" {
				return f.Currency
			}
		}
	}
	return "EUR"
}

func tripTypeForSearch(opts SearchOptions) string {
	if opts.ReturnDate != "" {
		return "round_trip"
	}
	return "one_way"
}

func kiwiSearchEligible(client *batchexec.Client, opts SearchOptions) bool {
	if client == nil || client != batchexec.SharedClient() {
		return false
	}
	return kiwiEligibleOptions(opts)
}

// skiplaggedSearchEligible mirrors kiwiSearchEligible's client guard so the
// Skiplagged provider only fires under the production shared client.
// Tests that inject a custom batchexec client via SearchFlightsWithClient
// auto-skip Skiplagged, preserving deterministic offline test behaviour
// (matches Kiwi's existing pattern; see PR #N for context).
func skiplaggedSearchEligible(client *batchexec.Client, opts SearchOptions) bool {
	if client == nil || client != batchexec.SharedClient() {
		return false
	}
	return skiplaggedEligibleOptions(opts)
}

func skiplaggedEligibleOptions(opts SearchOptions) bool {
	// Skiplagged supports return dates, cabin class, max stops, sort, and
	// adults — but not airline/alliance filters or baggage requirements.
	if len(opts.Airlines) > 0 || len(opts.Alliances) > 0 {
		return false
	}
	if opts.CarryOnBags > 0 || opts.CheckedBags > 0 || opts.RequireCheckedBag {
		return false
	}
	if opts.ExcludeBasic || opts.LessEmissions {
		return false
	}
	return true
}

func kiwiEligibleOptions(opts SearchOptions) bool {
	if opts.ReturnDate != "" {
		return false
	}
	if len(opts.Airlines) > 0 || len(opts.Alliances) > 0 {
		return false
	}
	if opts.CarryOnBags > 0 || opts.CheckedBags > 0 {
		return false
	}
	if opts.RequireCheckedBag || opts.ExcludeBasic || opts.LessEmissions {
		return false
	}
	return true
}

// ryanairSearchEligible mirrors the shared-client guard used by Kiwi/Skiplagged
// so the Ryanair provider only fires under the production shared client (tests
// that inject a custom client auto-skip it).
func ryanairSearchEligible(client *batchexec.Client, opts SearchOptions) bool {
	if client == nil || client != batchexec.SharedClient() {
		return false
	}
	return ryanairEligibleOptions(opts)
}

// ryanairEligibleOptions reports whether a search can be served by Ryanair's
// one-way Fare Finder. Ryanair is non-aligned, economy-only here, and the Fare
// Finder is one-way nonstop; round-trip / non-economy / alliance filters skip it.
func ryanairEligibleOptions(opts SearchOptions) bool {
	if opts.ReturnDate != "" {
		return false
	}
	if len(opts.Alliances) > 0 {
		return false
	}
	if opts.CabinClass != 0 && opts.CabinClass != models.Economy {
		return false
	}
	// If an airline filter is set, it must include Ryanair (FR).
	if len(opts.Airlines) > 0 {
		ok := false
		for _, a := range opts.Airlines {
			if strings.EqualFold(strings.TrimSpace(a), "FR") {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

// wizzairSearchEligible mirrors the shared-client guard used by Kiwi/Skiplagged/
// Ryanair so the Wizz Air provider only fires under the production shared client
// (tests that inject a custom client auto-skip it).
func wizzairSearchEligible(client *batchexec.Client, opts SearchOptions) bool {
	if client == nil || client != batchexec.SharedClient() {
		return false
	}
	return wizzairEligibleOptions(opts)
}

// wizzairEligibleOptions reports whether a search can be served by Wizz Air's
// timetable endpoint. Wizz is non-aligned and the timetable is one-way nonstop
// economy; round-trip / non-economy / alliance filters skip it. An airline
// filter, if present, must include Wizz Air (W6).
func wizzairEligibleOptions(opts SearchOptions) bool {
	if opts.ReturnDate != "" {
		return false
	}
	if len(opts.Alliances) > 0 {
		return false
	}
	if opts.CabinClass != 0 && opts.CabinClass != models.Economy {
		return false
	}
	if len(opts.Airlines) > 0 {
		ok := false
		for _, a := range opts.Airlines {
			if strings.EqualFold(strings.TrimSpace(a), "W6") {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

// transaviaSearchEligible gates the Transavia provider. Unlike the other LCC
// providers, Transavia requires a free developer API key (TRANSAVIA_API_KEY) —
// it mirrors the AFKLM opt-in semantics: a no-op skip when the key is absent.
// The shared-client guard keeps it out of injected-client unit tests.
func transaviaSearchEligible(client *batchexec.Client, opts SearchOptions) bool {
	if client == nil || client != batchexec.SharedClient() {
		return false
	}
	if !transaviaConfigured() {
		return false
	}
	return transaviaEligibleOptions(opts)
}

// transaviaEligibleOptions reports whether a search can be served by Transavia's
// Flight Offers API. Transavia is non-aligned and the offers search here is
// one-way; round-trip / alliance filters skip it. An airline filter, if present,
// must include Transavia (HV) or Transavia France (TO).
func transaviaEligibleOptions(opts SearchOptions) bool {
	if opts.ReturnDate != "" {
		return false
	}
	if len(opts.Alliances) > 0 {
		return false
	}
	if len(opts.Airlines) > 0 {
		ok := false
		for _, a := range opts.Airlines {
			code := strings.ToUpper(strings.TrimSpace(a))
			if code == "HV" || code == "TO" {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

// easyjetSearchEligible gates the easyJet provider. Like Transavia it is opt-in:
// the public availability API is Akamai bot-defended (HTTP 403), so it only
// fires when the operator supplies a reachable endpoint via EASYJET_API_BASE.
// The shared-client guard keeps it out of injected-client unit tests.
func easyjetSearchEligible(client *batchexec.Client, opts SearchOptions) bool {
	if client == nil || client != batchexec.SharedClient() {
		return false
	}
	if !easyjetConfigured() {
		return false
	}
	return easyjetEligibleOptions(opts)
}

// easyjetEligibleOptions reports whether a search can be served by easyJet's
// availability endpoint. easyJet is non-aligned and the availability search here
// is one-way nonstop economy; round-trip / non-economy / alliance filters skip
// it. An airline filter, if present, must include easyJet (U2).
func easyjetEligibleOptions(opts SearchOptions) bool {
	if opts.ReturnDate != "" {
		return false
	}
	if len(opts.Alliances) > 0 {
		return false
	}
	if opts.CabinClass != 0 && opts.CabinClass != models.Economy {
		return false
	}
	if len(opts.Airlines) > 0 {
		ok := false
		for _, a := range opts.Airlines {
			if strings.EqualFold(strings.TrimSpace(a), "U2") {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

// vuelingSearchEligible gates the Vueling provider. Like easyJet it is opt-in:
// the public booking/availability engine is Akamai Bot Manager-defended, so it
// only fires when the operator supplies a reachable endpoint via
// VUELING_API_BASE. The shared-client guard keeps it out of injected-client unit
// tests.
func vuelingSearchEligible(client *batchexec.Client, opts SearchOptions) bool {
	if client == nil || client != batchexec.SharedClient() {
		return false
	}
	if !vuelingConfigured() {
		return false
	}
	return vuelingEligibleOptions(opts)
}

// vuelingEligibleOptions reports whether a search can be served by Vueling's
// availability endpoint. Vueling is non-aligned and the availability search here
// is one-way nonstop economy; round-trip / non-economy / alliance filters skip
// it. An airline filter, if present, must include Vueling (VY).
func vuelingEligibleOptions(opts SearchOptions) bool {
	if opts.ReturnDate != "" {
		return false
	}
	if len(opts.Alliances) > 0 {
		return false
	}
	if opts.CabinClass != 0 && opts.CabinClass != models.Economy {
		return false
	}
	if len(opts.Airlines) > 0 {
		ok := false
		for _, a := range opts.Airlines {
			if strings.EqualFold(strings.TrimSpace(a), "VY") {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

// norwegianSearchEligible gates the Norwegian provider. Like easyJet and Vueling
// it is opt-in: the public site/booking funnel is Cloudflare Bot
// Management-defended (HTTP 403 `cf-mitigated: challenge`), so it only fires when
// the operator supplies a reachable endpoint via NORWEGIAN_API_BASE. The
// shared-client guard keeps it out of injected-client unit tests.
func norwegianSearchEligible(client *batchexec.Client, opts SearchOptions) bool {
	if client == nil || client != batchexec.SharedClient() {
		return false
	}
	if !norwegianConfigured() {
		return false
	}
	return norwegianEligibleOptions(opts)
}

// norwegianEligibleOptions reports whether a search can be served by Norwegian's
// availability endpoint. Norwegian is non-aligned and the availability search
// here is one-way nonstop economy; round-trip / non-economy / alliance filters
// skip it. An airline filter, if present, must include Norwegian (DY).
func norwegianEligibleOptions(opts SearchOptions) bool {
	if opts.ReturnDate != "" {
		return false
	}
	if len(opts.Alliances) > 0 {
		return false
	}
	if opts.CabinClass != 0 && opts.CabinClass != models.Economy {
		return false
	}
	if len(opts.Airlines) > 0 {
		ok := false
		for _, a := range opts.Airlines {
			if strings.EqualFold(strings.TrimSpace(a), "DY") {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

// okOrNoHit returns StatusCheckedNoHit when a provider succeeded but returned
// zero results (a definitive "checked, found nothing"), else StatusOK.
// Distinguishing this from a failure/timeout is the evidence-envelope contract.
func okOrNoHit(n int) string {
	if n == 0 {
		return models.StatusCheckedNoHit
	}
	return models.StatusOK
}
