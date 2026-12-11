package hotels

import (
	"encoding/json"
	"sort"

	"github.com/MikkoParkkola/trvl/internal/models"
)

// The source's initialHomecards is a cache keyed by listing ID; marker order
// is its search ranking. Walking every object in the hydration dictionary
// would also accept unrelated cards and destroy source order before a cap.
func spotahomePageCards(data map[string]any) ([]map[string]any, bool) {
	byID := map[string]map[string]any{}
	switch raw := data["initialHomecards"].(type) {
	case map[string]any:
		for key, value := range raw {
			card := rentalMap(value)
			if card != nil && spotahomeString(card["id"]) == key {
				byID[key] = card
			}
		}
	case []any:
		for _, value := range raw {
			card := rentalMap(value)
			if id := spotahomeString(card["id"]); id != "" {
				byID[id] = card
			}
		}
	default:
		return nil, false
	}
	markers, _ := data["initialMarkerList"].([]any)
	rows := make([]map[string]any, 0, len(byID))
	for _, raw := range markers {
		id := spotahomeString(rentalMap(raw)["id"])
		if card, exists := byID[id]; exists {
			rows = append(rows, card)
			delete(byID, id)
		}
	}
	// Some historical pages contain cards but no marker ordering. Preserve
	// those cards in a deterministic order without importing other objects.
	keys := make([]string, 0, len(byID))
	for id := range byID {
		keys = append(keys, id)
	}
	sort.Strings(keys)
	for _, id := range keys {
		rows = append(rows, byID[id])
	}
	return rows, true
}

func spotahomeMatchesLayout(h models.HotelResult, opts HotelSearchOptions) bool {
	for _, source := range h.SourceDetails {
		if source.Source != "spotahome" {
			continue
		}
		var facts map[string]any
		if json.Unmarshal(source.Details, &facts) != nil {
			continue
		}
		return rentalNumber(facts["bedrooms"]) >= float64(opts.MinBedrooms) && rentalNumber(facts["bathrooms"]) >= float64(opts.MinBathrooms) &&
			(!opts.InstantBook || facts["instant_booking"] == true)
	}
	return opts.MinBedrooms == 0 && opts.MinBathrooms == 0 && !opts.InstantBook
}
