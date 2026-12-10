// Package models — resolve.go provides multi-source resolution: collapsing the
// same physical flight or ground connection returned by several providers into
// one canonical result carrying a []PriceSource, exactly as MergeHotelResults
// does for hotels. Hotels need fuzzy geo matching (no stable cross-source id);
// flights and ground have precise identity (carrier+number+time / operator+
// station+time), so this uses deterministic exact-key matching — not haversine.
//
// Tracking: MIK-4951 (parent MIK-4948).
package models

import (
	"regexp"
	"sort"
	"strings"
	"time"
)

// ResolveSources collapses items sharing an identity key into one canonical
// item that accumulates sources via fold. The first occurrence of a key is
// canonical and is folded with itself to seed its source list. Items with an
// empty key are passed through unchanged (cannot be deduplicated).
func ResolveSources[T any](items []T, keyFn func(T) string, fold func(dst *T, src T)) []T {
	out := make([]T, 0, len(items))
	idx := make(map[string]int, len(items))
	for _, it := range items {
		k := keyFn(it)
		if k == "" {
			out = append(out, it)
			continue
		}
		if p, ok := idx[k]; ok {
			fold(&out[p], it)
			continue
		}
		seed := it
		fold(&seed, it)
		idx[k] = len(out)
		out = append(out, seed)
	}
	return out
}

// canonTimeKey normalizes a timestamp string for identity comparison.
func canonTimeKey(s string) string {
	s = strings.TrimSpace(s)
	t, ok := ParseTemporal(s)
	if !ok {
		return ""
	}
	// Date-only schedules are not individual departures. A wall-clock time
	// without a zone must not accidentally compare equal to a UTC instant.
	hasClock := strings.Contains(s, ":") || (isAllDigits(s) && (len(s) == 10 || len(s) == 13 || len(s) == 14))
	if !hasClock {
		return ""
	}
	format := "2006-01-02T15:04"
	if t.Second() != 0 || t.Nanosecond() != 0 {
		format = time.RFC3339Nano
	}
	absolute := strings.HasSuffix(strings.ToUpper(s), "Z") ||
		(isAllDigits(s) && (len(s) == 10 || len(s) == 13))
	if len(s) > 10 {
		tail := s[10:]
		absolute = absolute || strings.ContainsAny(tail, "+-")
	}
	if absolute {
		return t.UTC().Format(format)
	}
	return "wall:" + t.Format(format)
}

func canonPlaceKey(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

// FlightIdentityKey is the deterministic identity of an itinerary: the ordered
// sequence of (airline code + flight number + departure time) across its legs.
// Two provider results with the same key are the same physical flights.
func FlightIdentityKey(f FlightResult) string {
	if len(f.Legs) == 0 {
		return ""
	}
	for _, warning := range f.Warnings {
		if warning == "intermediate_segments_not_supplied" || warning == "provider_summary_without_segments" {
			return ""
		}
	}
	// A summary's endpoints and flight number cannot stand in for missing
	// connections. Round-trip direction labels account for both departures.
	directions := make(map[string]bool)
	for _, leg := range f.Legs {
		if leg.Direction != "" {
			directions[leg.Direction] = true
		}
	}
	minLegs := f.Stops + 1
	if directions["outbound"] && directions["inbound"] {
		minLegs++
	}
	if len(f.Legs) < minLegs {
		return ""
	}
	parts := make([]string, 0, len(f.Legs))
	for _, leg := range f.Legs {
		departure := canonTimeKey(leg.DepartureTime)
		if departure == "" {
			return ""
		}
		code := strings.ToUpper(strings.TrimSpace(leg.AirlineCode))
		num := strings.ToUpper(strings.TrimSpace(leg.FlightNumber))
		from, to := canonPlaceKey(leg.DepartureAirport.Code), canonPlaceKey(leg.ArrivalAirport.Code)
		arrival := canonTimeKey(leg.ArrivalTime)
		if num == "" {
			if from == "" || to == "" || arrival == "" {
				return ""
			}
			part := from + ">" + to + "@" + departure + "-" + arrival
			if code != "" {
				part = code + ":" + part
			}
			if leg.Direction != "" {
				part += ":" + leg.Direction
			}
			parts = append(parts, part)
			continue
		}
		if code != "" {
			num = strings.TrimLeft(strings.TrimPrefix(num, code), " -")
		}
		part := code + num + "@" + departure
		if from != "" || to != "" {
			part += ":" + from + ">" + to
		}
		if arrival != "" {
			part += "-" + arrival
		}
		if leg.Direction != "" {
			part += ":" + leg.Direction
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, "|")
}

// GroundIdentityKey is the deterministic identity of a ground connection:
// type + endpoints + times + the operator sequence of its legs.
func GroundIdentityKey(r GroundRoute) string {
	if r.Type == "" || len(r.Legs) == 0 || r.TransfersUnknown || r.Transfers >= len(r.Legs) || r.FareDate != "" {
		return ""
	}
	parts := []string{strings.ToLower(r.Type), r.Direction}
	for _, leg := range r.Legs {
		dep, arr := leg.Departure, leg.Arrival
		// A single stated direct leg may use the route's own endpoints.
		if len(r.Legs) == 1 && r.Transfers == 0 {
			if dep.Time == "" {
				dep = r.Departure
			}
			if arr.Time == "" {
				arr = r.Arrival
			}
		}
		from, to := groundStopKey(dep), groundStopKey(arr)
		departure, arrival := canonTimeKey(dep.Time), canonTimeKey(arr.Time)
		operator := canonPlaceKey(leg.Provider)
		kind := strings.ToLower(leg.Type)
		if kind == "" && len(r.Legs) == 1 {
			kind = strings.ToLower(r.Type)
		}
		if from == "" || to == "" || departure == "" || arrival == "" || operator == "" || kind == "" {
			return ""
		}
		parts = append(parts, kind+":"+operator+":"+strings.ToUpper(strings.TrimSpace(leg.ServiceNumber))+
			"|"+from+">"+to+"@"+departure+"-"+arrival)
	}
	return strings.Join(parts, "|")
}

var stationPlatformQualifier = regexp.MustCompile(`(?i)\s+\(bahnsteige? [0-9]+(?:\s*[-–]\s*[0-9]+)?\)$`)

func groundStopKey(stop GroundStop) string {
	if stop.ID != "" && stop.IDNamespace != "" {
		return strings.ToLower(stop.IDNamespace) + ":" + stop.ID
	}
	if stop.Station == "" {
		return ""
	}
	// A platform range is a presentation detail of the same station. Other
	// qualifiers (airport, bus terminal, branch) remain part of its identity.
	station := stationPlatformQualifier.ReplaceAllString(strings.TrimSpace(stop.Station), "")
	return canonPlaceKey(stop.City) + ":" + canonPlaceKey(station)
}

// dominantCurrency selects the currency for headline cheapest computation
// in an order-independent way: the currency with the highest number of
// Price>0 sources (most-represented). Ties are broken by the
// lexicographically smallest uppercased currency code (not first-seen order).
// Currency grouping is case-insensitive; the returned string is taken from
// a source's Currency value (as-is) to preserve existing casing style in results.
func dominantCurrency(sources []PriceSource) string {
	if len(sources) == 0 {
		return ""
	}
	count := map[string]int{}
	orig := map[string]string{} // upper -> a source's original Currency for that group
	for _, s := range sources {
		if s.Price <= 0 {
			continue
		}
		u := strings.ToUpper(strings.TrimSpace(s.Currency))
		if u == "" {
			continue
		}
		count[u]++
		if _, ok := orig[u]; !ok {
			orig[u] = s.Currency
		}
	}
	if len(count) == 0 {
		return ""
	}
	maxC := 0
	for _, c := range count {
		if c > maxC {
			maxC = c
		}
	}
	var best []string
	for u, c := range count {
		if c == maxC {
			best = append(best, u)
		}
	}
	sort.Strings(best)
	chosenU := best[0]
	if o, ok := orig[chosenU]; ok && o != "" {
		return o
	}
	return chosenU
}

// recomputeSourceEconomics sets the headline price to the cheapest source and
// fills Savings (dearest - cheapest) and the cheapest provider name. To avoid a
// false "cheapest" across currencies, comparison is restricted to sources that
// share the (now deterministically chosen) currency; differently-currency
// sources are kept in Sources but excluded from the min/savings math.
func recomputeSourceEconomics(sources []PriceSource) (cheapest float64, currency, cheapestProvider, bookingURL string, savings float64) {
	index, price, saving := bestFlightSource(sources)
	if index < 0 {
		return 0, "", "", "", 0
	}
	s := sources[index]
	currency = s.Currency
	if s.ComparablePrice > 0 && s.ComparableCurrency != "" {
		currency = s.ComparableCurrency
	}
	return price, currency, s.Provider, s.BookingURL, saving
}

func foldFlightSource(dst *FlightResult, src FlightResult) {
	dst.Sources = deduplicateSources(append(dst.Sources, flightSources(src)...))
	dst.SourceRefs = MergeSourceRefs(dst.SourceRefs, src.SourceRefs)
	for _, source := range dst.Sources {
		dst.SourceRefs = MergeSourceRefs(dst.SourceRefs, source.SourceRefs)
	}
	index, price, savings := bestFlightSource(dst.Sources)
	if index < 0 {
		dst.Price, dst.ComparablePrice = 0, 0
		dst.PriceProvenance = PriceUnavailable
		dst.CheapestSource, dst.Savings = "", 0
		return
	}
	winner := dst.Sources[index].Clone()
	dst.Price, dst.Currency, dst.Provider, dst.BookingURL = price, winner.Currency, winner.Provider, winner.BookingURL
	dst.PriceProvenance = winner.Provenance
	dst.SelfConnect = winner.SelfConnect != nil && *winner.SelfConnect
	dst.FareType, dst.Warnings = winner.FareType, winner.Warnings
	dst.CarryOnIncluded, dst.CheckedBagsIncluded = winner.CarryOnIncluded, winner.CheckedBagsIncluded
	dst.ComparablePrice, dst.ComparableBreakdown = winner.AllInPrice, winner.AllInBreakdown
	if winner.ComparablePrice > 0 && winner.ComparableCurrency != "" {
		dst.Currency = winner.ComparableCurrency
		if winner.AllInPrice > 0 && winner.Price > 0 {
			dst.ComparablePrice = winner.AllInPrice * winner.ComparablePrice / winner.Price
		}
	}
	dst.BookDirect = winner.BookDirect != nil && *winner.BookDirect
	dst.SegmentSources, dst.Confidence = winner.SegmentSources, winner.Confidence
	if len(winner.FlightLegs) > 0 {
		dst.Legs = winner.FlightLegs
	} else {
		// The canonical physical routing is still useful, but its first fare's
		// cabin and baggage facts do not describe a different winning quote.
		for i := range dst.Legs {
			dst.Legs[i].Cabin, dst.Legs[i].FareBrand = "", ""
			dst.Legs[i].CheckedBagIncluded, dst.Legs[i].SeatsRemaining = nil, nil
		}
	}
	dst.CheapestSource, dst.Savings = winner.Provider, savings
}

func flightSources(src FlightResult) []PriceSource {
	if len(src.Sources) > 0 {
		return ClonePriceSources(src.Sources)
	}
	now := time.Now()
	s := PriceSource{
		Provider: src.Provider, Price: src.Price, Currency: src.Currency,
		BookingURL: src.BookingURL, RetrievedAt: now,
		Freshness:  ClassifyFreshness(src.Provider, now, now),
		Provenance: src.PriceProvenance, SourceRefs: MergeSourceRefs(src.SourceRefs),
		FareType: src.FareType, Warnings: append([]string(nil), src.Warnings...),
		CarryOnIncluded: cloneValue(src.CarryOnIncluded), CheckedBagsIncluded: cloneValue(src.CheckedBagsIncluded),
		AllInPrice: src.ComparablePrice, AllInBreakdown: src.ComparableBreakdown,
		FlightLegs: cloneFlightLegs(src.Legs), Confidence: src.Confidence.Clone(),
		SegmentSources: ClonePriceSources(src.SegmentSources),
	}
	if src.SelfConnect {
		s.SelfConnect = cloneValue(&src.SelfConnect)
	}
	if src.BookDirect {
		s.BookDirect = cloneValue(&src.BookDirect)
	}
	return []PriceSource{s}
}

// EnsureFlightSourceQuotes captures raw provider quotes before a pipeline
// converts the headline. Existing nested offers stay intact and caller-owned.
func EnsureFlightSourceQuotes(f *FlightResult) {
	if f != nil {
		f.Sources = flightSources(*f)
	}
}

// flightQuotePrice maps a confirmed group total to the existing per-person
// flight headline. The original amount remains on PriceSource. An unknown
// group size is never silently treated as one person.
func flightQuotePrice(s PriceSource) (float64, bool) {
	if s.Price <= 0 || s.Currency == "" || !sourceAvailableForHeadline(s) {
		return 0, false
	}
	switch s.PriceBasis {
	case "group_total", "party_total":
		if s.Passengers == nil || *s.Passengers <= 0 {
			return 0, false
		}
		return s.Price / float64(*s.Passengers), true
	case "", "per_person", "per_passenger", "person_total", "flight_per_person":
		return s.Price, true
	default:
		return 0, false
	}
}

// FlightSourcePrice returns an eligible quote's per-person price in its
// explicitly converted comparison currency, or in its original currency when
// no conversion is available. The original source amount is never changed.
func FlightSourcePrice(source PriceSource) (float64, string, bool) {
	price, ok := flightQuotePrice(source)
	if !ok {
		return 0, "", false
	}
	currency := source.Currency
	if source.ComparablePrice > 0 && source.ComparableCurrency != "" {
		price *= source.ComparablePrice / source.Price
		currency = source.ComparableCurrency
	}
	return price, currency, true
}

func bestFlightSource(sources []PriceSource) (index int, perPerson, savings float64) {
	normalized := make([]PriceSource, len(sources))
	for i, source := range sources {
		normalized[i] = source
		price, currency, ok := FlightSourcePrice(source)
		if !ok {
			price = 0
		} else {
			normalized[i].Currency = currency
		}
		normalized[i].Price, normalized[i].PriceBasis = price, "per_person"
	}
	currency := strings.ToUpper(dominantCurrency(normalized))
	index = -1
	for i, source := range normalized {
		if source.Price <= 0 || strings.ToUpper(source.Currency) != currency {
			continue
		}
		if index < 0 || source.Price < normalized[index].Price ||
			(source.Price == normalized[index].Price && priceSourceIdentity(sources[i]) < priceSourceIdentity(sources[index])) {
			index = i
		}
	}
	if index < 0 {
		return -1, 0, 0
	}
	perPerson = normalized[index].Price
	comparison := comparableSources(normalized, normalized[index])
	maxPrice := perPerson
	for _, source := range comparison {
		if strings.EqualFold(source.Currency, currency) && source.Price > maxPrice {
			maxPrice = source.Price
		}
	}
	return index, perPerson, maxPrice - perPerson
}

// ResolveFlightSources collapses duplicate itineraries across providers into one
// FlightResult each, carrying every provider as a PriceSource, cheapest headline.
func ResolveFlightSources(flights []FlightResult) []FlightResult {
	prepared := make([]FlightResult, len(flights))
	for i, flight := range flights {
		prepared[i] = flight.Clone()
		prepared[i].Sources = flightSources(flight)
		for _, source := range prepared[i].Sources {
			prepared[i].SourceRefs = MergeSourceRefs(prepared[i].SourceRefs, source.SourceRefs)
		}
		// Even an incomplete itinerary with no merge key needs an honest
		// headline normalization; its raw group total is never a person fare.
		foldFlightSource(&prepared[i], prepared[i])
	}
	return ResolveSources(prepared, FlightIdentityKey, foldFlightSource)
}

// ResolveGroundSources collapses the same ground connection returned by
// several providers into one route carrying every provider as a PriceSource.
// The first occurrence keeps its place and its identity fields; every headline
// field comes from the single winning source (see groundHeadline). Routes with
// no identity key pass through unchanged.
func ResolveGroundSources(routes []GroundRoute) []GroundRoute {
	out := make([]GroundRoute, 0, len(routes))
	groups := map[string]int{}
	var members [][]GroundRoute
	for _, original := range routes {
		r := original.Clone()
		k := GroundIdentityKey(r)
		if k == "" {
			out = append(out, r)
			members = append(members, []GroundRoute{r})
			continue
		}
		if p, ok := groups[k]; ok {
			members[p] = append(members[p], r)
			continue
		}
		groups[k] = len(out)
		out = append(out, r)
		members = append(members, []GroundRoute{r})
	}
	for i, m := range members {
		out[i] = resolveGroundGroup(m)
	}
	return out
}

// resolveGroundGroup retains each provider's nested offers and selects one
// concrete quote. Losing cabins, seats and estimated schedules remain intact.
func resolveGroundGroup(m []GroundRoute) GroundRoute {
	dst := m[0].Clone()
	dst.Sources = nil
	for _, r := range m {
		dst.Sources = append(dst.Sources, groundSources(r)...)
		dst.SourceRefs = MergeSourceRefs(dst.SourceRefs, r.SourceRefs)
	}
	dst.Sources = deduplicateSources(dst.Sources)
	quotes := make([]GroundRoute, len(dst.Sources))
	for i, source := range dst.Sources {
		dst.SourceRefs = MergeSourceRefs(dst.SourceRefs, source.SourceRefs)
		price, maxPrice, comparable := source.Price, source.MaxPrice, source.ComparablePrice
		switch source.PriceBasis {
		case "group_total", "party_total":
			if source.Passengers == nil || *source.Passengers <= 0 {
				price, maxPrice, comparable = 0, 0, 0
			} else {
				party := float64(*source.Passengers)
				price, maxPrice, comparable = price/party, maxPrice/party, comparable/party
			}
		case "", "per_person", "per_passenger", "person_total":
		default:
			price, maxPrice, comparable = 0, 0, 0
		}
		if !sourceAvailableForHeadline(source) {
			price, maxPrice, comparable = 0, 0, 0
		}
		currency := source.Currency
		if price > 0 && comparable > 0 && source.ComparableCurrency != "" {
			if source.Price > 0 {
				maxPrice *= source.ComparablePrice / source.Price
			}
			price, currency = comparable, source.ComparableCurrency
		}
		quotes[i] = GroundRoute{Provider: source.Provider, Price: price, PriceMax: maxPrice,
			Currency: currency, PriceProvenance: source.Provenance, ComparablePrice: comparable,
			BookingURL: source.BookingURL, Amenities: source.Amenities, SeatsLeft: source.SeatsLeft,
			Confidence: source.Confidence}
	}
	winner, _ := groundHeadline(quotes)
	dst.Savings, dst.CheapestSource = 0, ""
	if winner < 0 {
		dst.Price, dst.ComparablePrice, dst.PriceMax = 0, 0, 0
		dst.PriceProvenance = PriceUnavailable
		return dst
	}
	source := dst.Sources[winner].Clone()
	win := quotes[winner]
	dst.Price, dst.Currency, dst.Provider, dst.BookingURL = win.Price, win.Currency, win.Provider, win.BookingURL
	dst.PriceMax, dst.Amenities, dst.SeatsLeft = win.PriceMax, source.Amenities, source.SeatsLeft
	dst.Confidence, dst.ComparablePrice, dst.PriceProvenance = source.Confidence, win.ComparablePrice, win.PriceProvenance
	if len(source.GroundLegs) > 0 {
		dst.Legs = source.GroundLegs
	} else {
		for i := range dst.Legs {
			dst.Legs[i].Amenities = nil
		}
	}
	dst.CheapestSource = win.Provider
	// Only comparable fare terms contribute to the claimed savings.
	var comparable []GroundRoute
	normalizedSource := source
	normalizedSource.PriceBasis = "per_person"
	key := quoteComparisonKey(normalizedSource)
	for i, other := range dst.Sources {
		other.PriceBasis = "per_person"
		if quoteComparisonKey(other) == key {
			comparable = append(comparable, quotes[i])
		}
	}
	_, dst.Savings = groundHeadline(comparable)
	return dst
}

func groundSources(r GroundRoute) []PriceSource {
	if len(r.Sources) > 0 {
		return ClonePriceSources(r.Sources)
	}
	now := time.Now()
	return []PriceSource{{
		Provider: r.Provider, Price: r.Price, MaxPrice: r.PriceMax, Currency: r.Currency,
		BookingURL: r.BookingURL, RetrievedAt: now, Freshness: groundSourceFreshness(r, now),
		Provenance: r.PriceProvenance, ComparablePrice: r.ComparablePrice,
		SourceRefs: MergeSourceRefs(r.SourceRefs), GroundLegs: cloneGroundLegs(r.Legs),
		Amenities: append([]string(nil), r.Amenities...), SeatsLeft: cloneValue(r.SeatsLeft), Confidence: r.Confidence.Clone(),
	}}
}

// EnsureGroundSourceQuotes captures source amounts, currencies and fare terms
// before the headline is normalized for the search's comparison currency.
func EnsureGroundSourceQuotes(r *GroundRoute) {
	if r != nil {
		r.Sources = groundSources(*r)
	}
}

// groundSourceFreshness: only a live fare has a retrieval age worth judging;
// an estimate is static and an unavailable price has none.
func groundSourceFreshness(r GroundRoute, now time.Time) string {
	switch {
	case r.Price <= 0 || r.PriceProvenance == PriceUnavailable:
		return ""
	case r.PriceProvenance == PriceLive:
		return ClassifyFreshness(r.Provider, now, now)
	default:
		return FreshnessStatic
	}
}

// groundHeadline picks the winning copy of one ground connection and the
// savings inside its group. Priced routes compete in one unit: the comparable
// group (ComparablePrice set by the normalise pass) when it is non-empty,
// otherwise the dominant raw currency. Inside that unit a live fare beats an
// estimate, and price decides within a tier. Savings is measured in the same
// unit and tier, so an estimate never reads as a saving against a live fare.
// Returns -1 when no copy is priced.
func groundHeadline(m []GroundRoute) (winner int, savings float64) {
	comparable := false
	for _, r := range m {
		if r.Price > 0 && r.ComparablePrice > 0 {
			comparable = true
			break
		}
	}
	var domU string
	if !comparable {
		srcs := make([]PriceSource, len(m))
		for i, r := range m {
			srcs[i] = PriceSource{Price: r.Price, Currency: r.Currency}
		}
		domU = strings.ToUpper(strings.TrimSpace(dominantCurrency(srcs)))
	}
	amount := func(r GroundRoute) float64 {
		if comparable {
			return r.ComparablePrice
		}
		return r.Price
	}
	inUnit := func(r GroundRoute) bool {
		if r.Price <= 0 {
			return false
		}
		if comparable {
			return r.ComparablePrice > 0
		}
		return strings.ToUpper(strings.TrimSpace(r.Currency)) == domU
	}
	tier := func(r GroundRoute) int {
		if r.PriceProvenance == PriceLive {
			return 0
		}
		return 1
	}
	winner = -1
	for i, r := range m {
		if !inUnit(r) {
			continue
		}
		if winner < 0 || tier(r) < tier(m[winner]) || (tier(r) == tier(m[winner]) && amount(r) < amount(m[winner])) {
			winner = i
		}
	}
	if winner < 0 {
		return -1, 0
	}
	maxAmt := 0.0
	for _, r := range m {
		if inUnit(r) && tier(r) == tier(m[winner]) && amount(r) > maxAmt {
			maxAmt = amount(r)
		}
	}
	return winner, maxAmt - amount(m[winner])
}

// SortFlightsByPrice is a stable cheapest-first sort helper (price 0 sinks last).
func SortFlightsByPrice(flights []FlightResult) {
	sort.SliceStable(flights, func(i, j int) bool {
		a, b := flights[i].Price, flights[j].Price
		if a <= 0 {
			return false
		}
		if b <= 0 {
			return true
		}
		return a < b
	})
}
