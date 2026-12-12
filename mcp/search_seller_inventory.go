package mcp

import (
	"maps"
	"slices"
	"strings"

	"github.com/MikkoParkkola/trvl/internal/cars"
	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

// collectSearchSellers runs on the search rows before display limits. Pass
// []any{hotels, offers, ...} to combine discovery and verification evidence.
// A channel or an itinerary's carrier alone is not evidence of a seller.
func collectSearchSellers(data any) map[string][]string {
	names := make(searchSellerInventory)
	names.collect(data)
	out := make(map[string][]string, len(names))
	for id, labels := range names {
		out[id] = slices.Sorted(maps.Values(labels))
	}
	return out
}

// Keep the actual spelling returned by each channel. The key is only for
// deduplication, never for routing or rewriting a seller's link.
type searchSellerInventory map[string]map[string]string

func (m searchSellerInventory) add(id, label string) {
	label = strings.Join(strings.Fields(sanitizeProviderText(label)), " ")
	key := sellerKey(label)
	switch key {
	case "", "unknown", "provider", "n/a", "-":
		return
	}
	id = normalizeName(sanitizeProviderText(id))
	if sources.Retired(id) || id == "" || id == "unknown" || id == "all" || strings.ContainsAny(id, "/:?#") ||
		strings.Contains(key, "://") || strings.HasPrefix(key, "www.") ||
		strings.HasPrefix(key, "/") || strings.ContainsAny(key, "?@") {
		return
	}
	if host, _, ok := strings.Cut(key, "/"); ok && strings.Contains(host, ".") {
		return
	}
	if id == "google hotels" {
		id = "google_hotels"
	}
	// Keep external adapter IDs (e.g. serpapi) and do not collapse
	// independent channels such as airbnb and openbnb into a family.
	if m[id] == nil {
		if ids, err := sources.Normalize([]string{id}, ""); err == nil && len(ids) == 1 {
			id = ids[0]
		}
		if m[id] == nil {
			m[id] = make(map[string]string)
		}
	}
	// Prefer the fuller returned spelling, independently of rank or worker order.
	if prev := m[id][key]; len(label) > len(prev) || len(label) == len(prev) && label < prev {
		m[id][key] = label
	}
}

func (m searchSellerInventory) prices(quotes []models.PriceSource) {
	for i := range quotes {
		q := &quotes[i]
		m.add(q.Provider, q.Seller)
		m.prices(q.SegmentSources)
	}
}

func (m searchSellerInventory) room(source, provider string, options []models.RoomInventoryQuote) {
	// Native Google and SerpAPI rooms default to "Google Hotels" when no
	// partner was supplied. Search-only lead-ins likewise echo a channel.
	// Direct inventory, e.g. Booking.com, can name its own seller.
	key := sellerKey(provider)
	if key != "google hotels" && (key != sellerKey(source) || channelKind(normalizeName(source)) == "direct") {
		m.add(source, provider)
	}
	for i := range options {
		q := &options[i]
		m.room(q.Source, q.Provider, nil)
	}
}

func (m searchSellerInventory) collect(data any) {
	switch rows := data.(type) {
	case []any:
		for _, group := range rows {
			m.collect(group)
		}
	case []models.PriceSource:
		m.prices(rows)
	case []models.HotelResult:
		for i := range rows {
			m.prices(rows[i].Sources)
			m.collect(rows[i].RoomTypes)
		}
	case []accommodationCandidate:
		for i := range rows {
			m.prices(rows[i].Sources)
		}
	case []models.Room:
		for i := range rows {
			m.room(rows[i].Source, rows[i].Provider, rows[i].InventoryOptions)
		}
	case []hotels.RoomType:
		for i := range rows {
			m.room(rows[i].Source, rows[i].Provider, rows[i].InventoryOptions)
		}
	case []models.AccommodationOffer:
		for i := range rows {
			m.room(rows[i].Source, rows[i].Provider, rows[i].InventoryOptions)
		}
	case []models.RoomInventoryQuote:
		for i := range rows {
			m.room(rows[i].Source, rows[i].Provider, nil)
		}
	case []models.FlightResult:
		for i := range rows {
			m.prices(rows[i].Sources)
			m.prices(rows[i].SegmentSources)
		}
	case []models.GroundRoute:
		for i := range rows {
			m.prices(rows[i].Sources)
		}
	case []models.CarOffer:
		// Skyscanner is the only acquisition channel in cars.Search.
		// Provider is the booking agent (or a synthetic Skyscanner label
		// when absent), while Supplier is the actual rental company.
		for i := range rows {
			if normalizeName(rows[i].Provider) != cars.ProviderSkyscanner {
				m.add(cars.ProviderSkyscanner, rows[i].Provider)
			}
			m.add(cars.ProviderSkyscanner, rows[i].Supplier)
		}
	}
}
