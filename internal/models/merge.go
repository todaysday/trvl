package models

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode"
)

// HasExternalProviderSource returns true if the hotel has at least one price
// source from an external provider (not google_hotels or trivago). External
// results may lack rating/review data and should not be penalised by quality
// filters designed for Google's well-annotated results.
func HasExternalProviderSource(h HotelResult) bool {
	for _, s := range h.Sources {
		if s.Provider != "google_hotels" && s.Provider != "trivago" && s.Provider != "" {
			return true
		}
	}
	return false
}

// MergeHotelResults deduplicates hotels from multiple sources. When the same
// hotel appears from different providers, sources are merged into a single
// HotelResult with the most trusted quote as primary and all provider prices
// preserved in Sources.
//
// Matching uses case-insensitive name normalization. When names match but
// could be ambiguous (e.g. "Hilton" in different cities), normalized address
// equality or geo-proximity within maxDistanceMeters is used as a tiebreaker.
func MergeHotelResults(sources ...[]HotelResult) []HotelResult {
	const maxDistanceMeters = 100.0
	const geoMergeMeters = 50.0
	result := make([]HotelResult, 0)
	for _, batch := range sources {
		for _, original := range batch {
			h := original.Clone()
			h.SourceRefs = hotelSourceRefs(h)
			h.SourceDetails = hotelSourceDetails(h)
			// A seller can appear through multiple acquisition channels. A
			// merged headline is not enough to attribute an unlabelled room.
			if len(h.RoomTypes) > 0 {
				channel := hotelFactProvider(HotelResult{Sources: h.Sources})
				for i := range h.RoomTypes {
					if h.RoomTypes[i].Source == "" {
						h.RoomTypes[i].Source = channel
					}
				}
			}
			h.RoomTypes = mergeHotelRoomTypes(nil, h.RoomTypes)
			h.Sources = buildSources(h)
			match := -1
			for i := range result {
				existing := &result[i]
				// A shared property ID does not make a dorm bed and a private room interchangeable.
				if existing.HostelworldInventory != h.HostelworldInventory {
					continue
				}
				sameRef, conflict := sourceRefMatch(existing.SourceRefs, h.SourceRefs)
				if conflict {
					continue
				}
				if sameRef {
					match = i
					break
				}
				sameName := normalizeName(existing.Name) == normalizeName(h.Name)
				nearName := existing.Lat != 0 && h.Lat != 0 &&
					haversineMeters(existing.Lat, existing.Lon, h.Lat, h.Lon) <= geoMergeMeters &&
					NameSimilar(normalizeName(existing.Name), normalizeName(h.Name))
				if (sameName || nearName) && sameHotelCandidate(*existing, h, maxDistanceMeters) {
					match = i
					break
				}
			}
			if match < 0 {
				result = append(result, h)
				continue
			}
			existing := &result[match]
			existing.Sources = deduplicateSources(append(existing.Sources, h.Sources...))
			existing.SourceRefs = MergeSourceRefs(existing.SourceRefs, h.SourceRefs)
			existing.SourceDetails = mergeHotelSourceDetails(existing.SourceDetails, h.SourceDetails)
			// Rating, its scale, and its review population always travel together.
			if existing.Rating == 0 && h.Rating > 0 {
				existing.Rating, existing.RatingScale, existing.ReviewCount = h.Rating, h.RatingScale, h.ReviewCount
			}
			if existing.Stars == 0 && h.Stars > 0 {
				existing.Stars = h.Stars
			}
			// Preserve the legacy Google detail ID, with all original IDs in refs.
			if h.HotelID != "" && (existing.HotelID == "" ||
				(!IsGoogleHotelID(existing.HotelID) && IsGoogleHotelID(h.HotelID))) {
				existing.HotelID = h.HotelID
			}
			if h.Address != "" && (existing.Address == "" ||
				(streetAddress(existing.Address) == "" && streetAddress(h.Address) != "")) {
				existing.Address = h.Address
			}
			if existing.Lat == 0 && h.Lat != 0 {
				existing.Lat, existing.Lon = h.Lat, h.Lon
			}
			if existing.BookingURL == "" {
				existing.BookingURL = h.BookingURL
			}
			if existing.Description == "" {
				existing.Description = h.Description
			}
			if existing.ImageURL == "" {
				existing.ImageURL = h.ImageURL
			}
			if existing.Neighborhood == "" {
				existing.Neighborhood = h.Neighborhood
			}
			if existing.PropertyType == "" {
				existing.PropertyType = h.PropertyType
			}
			for _, amenity := range h.Amenities {
				existing.Amenities = appendUniqueString(existing.Amenities, amenity)
			}
			for _, warning := range h.PriceWarnings {
				existing.PriceWarnings = appendUniqueString(existing.PriceWarnings, warning)
			}
			existing.RoomTypes = mergeHotelRoomTypes(existing.RoomTypes, h.RoomTypes)
		}
	}
	FinalizeHotelPriceTrust(result, "", time.Now(), nil)
	return result
}

// MergeHotelRooms preserves every distinct room/rate and returns independent
// copies. Only identical offers from the same source are deduplicated.
func MergeHotelRooms(existing, incoming []Room) []Room {
	return mergeHotelRoomTypes(existing, incoming)
}

func mergeHotelRoomTypes(existing, incoming []Room) []Room {
	if len(existing)+len(incoming) == 0 {
		return nil
	}
	out := make([]Room, 0, len(existing)+len(incoming))
	seen := make(map[string]int, cap(out))
	for _, rooms := range [][]Room{existing, incoming} {
		for _, room := range rooms {
			key := hotelRoomTypeKey(room)
			if i, ok := seen[key]; ok && key != "" {
				out[i].InventoryOptions = append(out[i].InventoryOptions, room.InventoryOptions...)
				continue
			}
			seen[key] = len(out)
			out = append(out, cloneRoom(room))
		}
	}
	for i := range out {
		out[i].InventoryOptions = MergeRoomInventoryQuotes(out[i].InventoryOptions)
	}
	return out
}

func hotelRoomTypeKey(room Room) string {
	// A later sighting may add options for this exact base rate.
	room.InventoryOptions = nil
	room.ChildrenAges = slices.Clone(room.ChildrenAges)
	slices.Sort(room.ChildrenAges)
	room.Currency = strings.ToUpper(strings.TrimSpace(room.Currency))
	room.SourceRefs = sortedSourceRefs(room.SourceRefs)
	// Every supplied term participates: same price is not proof of the same
	// room/rate, and Source is distinct from the seller in Provider.
	key, _ := json.Marshal(room)
	return string(key)
}

func cloneRoom(room Room) Room {
	return room.Clone()
}

// ComputeSavings populates Savings and CheapestSource for each hotel that has
// multiple price sources. Savings = max(sources.price) - min(sources.price).
// Only set when there are 2+ sources with different prices.
func ComputeSavings(hotels []HotelResult) {
	for i := range hotels {
		h := &hotels[i]
		h.Savings, h.CheapestSource = 0, ""
		group := largestComparableGroup(h.Sources, true)
		if len(group) >= 2 {
			h.Savings, h.CheapestSource = savingsIn(group, strings.ToUpper(group[0].Currency), nil)
		}
	}
}

func sameHotelCandidate(existing, incoming HotelResult, maxDistanceMeters float64) bool {
	sameRef, conflict := sourceRefMatch(hotelSourceRefs(existing), hotelSourceRefs(incoming))
	if conflict {
		return false
	}
	if sameRef {
		return true
	}
	// A location identifies a building, not a particular apartment in it.
	// Individual units require a shared, stable property ID.
	if individualAccommodation(existing) || individualAccommodation(incoming) {
		return false
	}
	existingAddress := normalizeAddress(streetAddress(existing.Address))
	incomingAddress := normalizeAddress(streetAddress(incoming.Address))
	if existingAddress != "" && incomingAddress != "" {
		return existingAddress == incomingAddress
	}
	if existing.Lat != 0 && incoming.Lat != 0 {
		return haversineMeters(existing.Lat, existing.Lon, incoming.Lat, incoming.Lon) <= maxDistanceMeters
	}
	// Even a long name can be reused by unrelated properties. Without a
	// location or a shared ID, keep both candidates and their distinct offers.
	return false
}

func individualAccommodation(h HotelResult) bool {
	switch strings.ToLower(strings.TrimSpace(h.PropertyType)) {
	case "apartment", "vacation_rental", "entire_apartment", "entire_home", "private_room", "shared_room", "villa":
		return true
	}
	for _, ref := range h.SourceRefs {
		if sourceRefDomain(ref) == "namespace:airbnb" && !strings.Contains(strings.ToLower(h.PropertyType), "hotel") {
			return true
		}
	}
	return false
}

func hotelDisambiguationKey(h HotelResult) string {
	base := normalizeName(h.Name)
	if address := normalizeAddress(h.Address); address != "" {
		return base + "|" + address
	}
	if h.Lat != 0 || h.Lon != 0 {
		return fmt.Sprintf("%s|%.5f,%.5f", base, h.Lat, h.Lon)
	}
	return base + "|unknown"
}

// deduplicateSources removes only identical offers, preserving different rate
// IDs, sellers, dates, occupancy, links, rooms and cancellation/baggage terms.
func deduplicateSources(sources []PriceSource) []PriceSource {
	seen := make(map[string]int, len(sources))
	out := make([]PriceSource, 0, len(sources))
	for _, s := range sources {
		key := priceSourceIdentity(s)
		if index, ok := seen[key]; ok && key != "" {
			if s.RetrievedAt.After(out[index].RetrievedAt) {
				out[index] = s.Clone()
			}
			continue
		}
		seen[key] = len(out)
		out = append(out, s.Clone())
	}
	return out
}

// streetAddress returns address, or "" when it names only a place: every
// comma part is an alias-table city, a country, or a postcode before one
// place word ("75001 Paris"). When a country follows exactly one other part,
// that part may also be any digit-free or postcode-led place ("Paris,
// France", "2500 Baden bei Wien, Austria"). A city-only address can neither
// tell two hotels apart nor improve on a street; "Rue de Rivoli, Paris",
// "123 Main St" and "Kärntner Ring, Vienna, Austria" stay streets.
func streetAddress(address string) string {
	var parts []string
	countries := 0
	for _, part := range strings.Split(address, ",") {
		if part = strings.TrimSpace(part); part != "" {
			parts = append(parts, part)
			if IsCountryName(part) {
				countries++
			}
		}
	}
	lonePlace := countries > 0 && len(parts)-countries == 1
	for _, part := range parts {
		if !placeOnlyPart(part, lonePlace) {
			return address
		}
	}
	return ""
}

// placeOnlyPart reports whether part names only a place; lonePlace widens it
// to any place for the single non-country part next to a country.
func placeOnlyPart(part string, lonePlace bool) bool {
	if isAliasCity(part) || IsCountryName(part) {
		return true
	}
	digitFree := !strings.ContainsFunc(part, unicode.IsDigit)
	postcode, place, ok := strings.Cut(part, " ")
	if ok && IsPostcode(postcode) && !strings.ContainsFunc(place, unicode.IsDigit) {
		return lonePlace || !strings.Contains(place, " ")
	}
	return digitFree && lonePlace
}

// isAliasCity reports whether s is a CityAliases city, English or local.
func isAliasCity(s string) bool {
	s = strings.TrimSpace(s)
	if _, ok := CityAliases[strings.ToLower(s)]; ok {
		return true
	}
	for _, local := range CityAliases {
		if strings.EqualFold(s, local) {
			return true
		}
	}
	return false
}

// IsPostcode reports a run of three to six ASCII digits.
func IsPostcode(s string) bool {
	if len(s) < 3 || len(s) > 6 {
		return false
	}
	return !strings.ContainsFunc(s, func(r rune) bool { return r < '0' || r > '9' })
}

// buildSources returns a HotelResult's sources, or one built from its own
// price. A row without a headline price keeps the sources it has: they still
// say where the hotel was found.
func buildSources(h HotelResult) []PriceSource {
	out := ClonePriceSources(h.Sources)
	if len(out) > 0 {
		if len(out) == 1 && out[0].Price == h.Price && strings.EqualFold(out[0].Currency, h.Currency) {
			if out[0].BookingURL == "" {
				out[0].BookingURL = h.BookingURL
			}
			if out[0].PriceBasis == "" {
				out[0].PriceBasis = h.PriceBasis
			}
			if out[0].NightlyPrice == 0 && out[0].TotalPrice == 0 && (out[0].PriceScope == "" || out[0].PriceScope == h.PriceScope) {
				out[0].NightlyPrice, out[0].TotalPrice = h.NightlyPrice, h.TotalPrice
				out[0].PriceScope, out[0].PriceDerived = h.PriceScope, h.PriceDerived
			}
			if out[0].PriceConfidence == "" {
				out[0].PriceConfidence = h.PriceConfidence
			}
		}
		// Property-level refs belong on the property. Never attach all other
		// sellers' refs to a lone quote when a merged row is searched again.
		for i := range out {
			for _, ref := range h.SourceRefs {
				if ref.Source == out[i].Provider && ref.ID != "" && ref.Kind == "" && ref.Namespace != "search_name" {
					out[i].SourceRefs = MergeSourceRefs(out[i].SourceRefs, []SourceRef{ref})
				}
			}
		}
	} else if h.Price > 0 {
		out = []PriceSource{{
			Provider: h.HeadlineProvider, Price: h.Price, Currency: h.Currency,
			NightlyPrice: h.NightlyPrice, TotalPrice: h.TotalPrice, PriceScope: h.PriceScope, PriceDerived: h.PriceDerived,
			BookingURL: h.BookingURL, PriceBasis: h.PriceBasis,
			PriceConfidence: h.PriceConfidence, RetrievedAt: h.RetrievedAt,
			Freshness: h.Freshness, SourceRefs: MergeSourceRefs(h.SourceRefs),
		}}
	}
	// Normalize the same defaults before comparing raw and previously
	// finalized rows. A missing retrieval time stays missing until finalize.
	return deduplicateSources(finalizePriceSources(out, time.Time{}))
}

// brandSuffixes are hotel chain brand suffixes that different providers
// append inconsistently. Stripping them improves cross-provider dedup
// hit rate (e.g. "Holiday Inn Express Arena Towers by IHG" vs
// "Holiday Inn Express Arena Towers").
var brandSuffixes = []string{
	" by ihg", " powered by radisson hotels", " powered by radisson",
	" an ihg hotel", " a marriott hotel", " by marriott",
	" by hilton", " by hyatt", " by accor", " by wyndham",
	" by choice hotels", " by best western",
	" autograph collection", " tribute portfolio",
	" curio collection", " tapestry collection",
}

// normalizeName lowercases, trims whitespace, strips brand suffixes,
// removes punctuation, and collapses internal spaces. This maximizes
// cross-provider dedup hits where providers use different name variants
// for the same physical property.
func normalizeName(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	// Strip brand suffixes.
	for _, suffix := range brandSuffixes {
		if strings.HasSuffix(name, suffix) {
			name = strings.TrimSuffix(name, suffix)
			break
		}
	}
	// Remove common punctuation that varies across providers.
	name = strings.NewReplacer(
		",", "", ".", "", "-", " ", "'", "", "'", "", "\"", "",
		"(", "", ")", "", "&", "and",
	).Replace(name)
	// Collapse multiple spaces.
	for strings.Contains(name, "  ") {
		name = strings.ReplaceAll(name, "  ", " ")
	}
	return strings.TrimSpace(name)
}

func normalizeAddress(address string) string {
	address = strings.ToLower(strings.TrimSpace(address))
	replacer := strings.NewReplacer(",", " ", ".", " ", ";", " ", ":", " ", "-", " ", "/", " ")
	address = replacer.Replace(address)
	for strings.Contains(address, "  ") {
		address = strings.ReplaceAll(address, "  ", " ")
	}
	return address
}

// NameSimilar returns true if two normalized hotel names are similar enough to
// consider them the same property. This is used as a guard for geo-proximity
// merging to prevent unrelated nearby hotels from collapsing.
//
// The algorithm uses word-level Jaccard similarity: the intersection of words
// divided by the union of words. A threshold of 0.5 means at least half the
// words must overlap. Both names must also have at least 2 words each to
// prevent trivially short names from matching.
func NameSimilar(a, b string) bool {
	wordsA := strings.Fields(a)
	wordsB := strings.Fields(b)
	if len(wordsA) < 2 || len(wordsB) < 2 {
		return a == b // very short names must match exactly
	}

	setA := make(map[string]struct{}, len(wordsA))
	for _, w := range wordsA {
		setA[w] = struct{}{}
	}
	setB := make(map[string]struct{}, len(wordsB))
	for _, w := range wordsB {
		setB[w] = struct{}{}
	}

	intersection := 0
	for w := range setA {
		if _, ok := setB[w]; ok {
			intersection++
		}
	}

	union := len(setA)
	for w := range setB {
		if _, ok := setA[w]; !ok {
			union++
		}
	}

	if union == 0 {
		return false
	}
	return float64(intersection)/float64(union) >= 0.5
}

// haversineMeters returns the distance in meters between two lat/lon points.
func haversineMeters(lat1, lon1, lat2, lon2 float64) float64 {
	const earthRadiusMeters = 6_371_000.0
	dLat := (lat2 - lat1) * math.Pi / 180
	dLon := (lon2 - lon1) * math.Pi / 180
	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(lat1*math.Pi/180)*math.Cos(lat2*math.Pi/180)*
			math.Sin(dLon/2)*math.Sin(dLon/2)
	c := 2 * math.Atan2(math.Sqrt(a), math.Sqrt(1-a))
	return earthRadiusMeters * c
}

// HotelIdentityMatch applies the same identity rules used for hotel merging
// to a follow-up search. Conflicting coordinates disqualify a name/address
// match, and an individual apartment always needs a shared stable ID.
func HotelIdentityMatch(a, b HotelResult) string {
	same, conflict := sourceRefMatch(a.SourceRefs, b.SourceRefs)
	if conflict {
		return ""
	}
	if same {
		return "property_id"
	}
	if normalizeName(a.Name) == "" || normalizeName(a.Name) != normalizeName(b.Name) {
		return ""
	}
	if a.Lat != 0 && b.Lat != 0 && haversineMeters(a.Lat, a.Lon, b.Lat, b.Lon) > 100 {
		return ""
	}
	if !sameHotelCandidate(a, b, 100) {
		return ""
	}
	if streetAddress(a.Address) != "" && streetAddress(b.Address) != "" {
		return "name_and_address"
	}
	return "name_and_coordinates"
}
