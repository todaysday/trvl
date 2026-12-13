package mcp

import (
	"reflect"
	"slices"

	"github.com/MikkoParkkola/trvl/internal/models"
)

// A merged listing can carry both an identified property and the same
// channel's bare link. Keep every distinct ID, namespace and quote kind.
func compactHotelRefs(refs []models.SourceRef) []models.SourceRef {
	if len(refs) < 2 {
		return refs
	}
	type link struct{ source, url string }
	identified := make(map[link]bool)
	for _, r := range refs {
		if r.Kind == "" && r.ID != "" && r.URL != "" {
			identified[link{r.Source, r.URL}] = true
		}
	}
	return slices.DeleteFunc(slices.Clone(refs), func(r models.SourceRef) bool {
		return r.ID == "" && r.Kind == "" && r.Namespace == "" && identified[link{r.Source, r.URL}]
	})
}

// Compact the display copy only. Keep the original provider evidence for
// captureHotels, price verification, comparisons and detail lookups.
func discoveryRows(hotels []models.HotelResult, rooms bool) []models.HotelResult {
	rows := slices.Clone(hotels)
	for i := range rows {
		h := &rows[i]
		if len(h.SourceRefs) == 0 {
			continue
		}
		h.SourceRefs = compactHotelRefs(h.SourceRefs)
		// Galleries and raw provider responses belong to individual details.
		// Preserve rating scales and any indication that filters were relaxed.
		details := make([]models.HotelSourceDetails, 0, len(h.SourceDetails))
		for _, d := range h.SourceDetails {
			d.Description, d.ImageURLs, d.Details, d.Amenities = "", nil, nil, nil
			if d.Source != "" || d.Rating != nil || d.ReviewCount != nil || len(d.RelaxedAmenities) > 0 || d.AmenityMatchStatus != "" {
				details = append(details, d)
			}
		}
		h.SourceDetails = details
		if !rooms {
			h.RoomTypes = nil
		}
		h.Description = ""
		h.Sources = slices.Clone(h.Sources)
		for j := range h.Sources {
			s := &h.Sources[j]
			if s.BookingURL == h.BookingURL {
				s.BookingURL = ""
			}
			s.SourceRefs = compactHotelRefs(s.SourceRefs)
			if slices.Equal(s.SourceRefs, h.SourceRefs) {
				s.SourceRefs = nil
			}
		}
	}
	return rows
}

// A seller may report a genuinely different itinerary or ticket structure.
// Only suppress exact copies. Keep the seller, currency, party basis, price,
// terms, warnings and links for every variant.
func compactFlight(row *models.FlightResult) {
	row.Sources = slices.Clone(row.Sources)
	for i := range row.Sources {
		q := &row.Sources[i]
		if reflect.DeepEqual(q.FlightLegs, row.Legs) {
			q.FlightLegs = nil
		}
		if reflect.DeepEqual(q.SourceRefs, row.SourceRefs) {
			q.SourceRefs = nil
		}
	}
}
