package mcp

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/preferences"
)

// Metadata belongs to the provider, not any single hotel. In particular a
// cursor and partial stays can survive an empty exact-date search.
func captureOpenBNB(ctx context.Context, req hotelSearchRequest, meta *models.HotelSearchMetadata) {
	c, ok := ctx.Value(captureKey{}).(*searchCapture)
	if !ok {
		return
	}
	if meta == nil {
		return
	}
	copy := *meta
	alts := models.HotelSearchResult{Hotels: slices.Clone(meta.Alternatives)}
	if req.Prefs != nil {
		alts.Hotels = preferences.FilterHotelsForSort(alts.Hotels, req.Location, req.Prefs, req.Options.Sort)
	}
	hotels.ApplySharedHotelPolicy(&alts, len(req.Options.ChildrenAges) > 0 || req.Options.Infants > 0)
	copy.Alternatives = alts.Hotels
	c.openbnb = &copy
	captureSellers(ctx, alts.Hotels)
}

func openBNBReplySpace(data any) int {
	var m *models.HotelSearchMetadata
	switch v := data.(type) {
	case hotelSearchResponse:
		if v.HotelSearchResult != nil {
			m = v.SearchMetadata
		}
	case accommodationSearchResponse:
		m = v.searchMetadata
	case hotelDetailsSearchResponse:
		m = v.searchMetadata
	}
	if m != nil {
		// Keep room for pagination and at least a few shorter stays, even
		// with a full page of exact hits. Extra rows use remaining space.
		return min(12000, encodedSize(m.Metadata)+256) + 1600*min(4, len(m.Alternatives))
	}
	return 0
}

func dateAlternative(h models.HotelResult, stay map[string]any) map[string]any {
	if len(h.Sources) == 0 {
		return nil
	}
	q := h.Sources[0]
	if q.CheckIn == "" || q.CheckOut == "" {
		return nil
	}
	actual := maps.Clone(stay)
	actual["check_in"], actual["check_out"] = q.CheckIn, q.CheckOut
	row := map[string]any{
		"name": h.Name, "hotel_id": h.HotelID, "headline_provider": "openbnb",
		"source_refs": h.SourceRefs, "detail_params": actual,
		"availability": q.Availability, "check_in": q.CheckIn, "check_out": q.CheckOut,
		"requested_check_in": stay["check_in"], "requested_check_out": stay["check_out"],
		"nights": stayNights(q.CheckIn, q.CheckOut),
	}
	if q.CoveredRequestedNights != nil {
		row["covered_requested_nights"] = *q.CoveredRequestedNights
	}
	if q.AvailabilityLabel != "" {
		row["availability_label"] = q.AvailabilityLabel
	}
	if h.BookingURL != "" {
		row["booking_url"] = h.BookingURL
	}
	if h.ImageURL != "" {
		row["image_url"] = h.ImageURL
	}
	if h.Description != "" {
		row["description"] = h.Description
	}
	if h.Lat != 0 || h.Lon != 0 {
		row["lat"], row["lon"] = h.Lat, h.Lon
	}
	if h.Rating > 0 {
		row["rating"], row["rating_scale"] = h.Rating, h.RatingScale
	}
	if h.ReviewCount > 0 {
		row["review_count"] = h.ReviewCount
	}
	if q.NightlyPrice > 0 {
		row["nightly_price"] = q.NightlyPrice
	}
	if q.TotalPrice > 0 {
		row["total_price"] = q.TotalPrice
	}
	if q.PriceDerived != "" {
		row["price_derived"] = q.PriceDerived
	}
	if q.Currency != "" {
		row["currency"] = q.Currency
	}
	if q.TaxesFeesIncluded != nil {
		row["taxes_fees_included"] = *q.TaxesFeesIncluded
	}
	if len(q.Warnings) > 0 {
		row["price_warnings"] = q.Warnings
	}
	if len(h.UnverifiedAmenities) > 0 {
		row["unverified_amenities"] = h.UnverifiedAmenities
	}
	if len(h.SourceDetails) > 0 {
		d := h.SourceDetails[0]
		if len(d.RelaxedAmenities) > 0 {
			row["relaxed_amenities"] = d.RelaxedAmenities
		}
		if d.AmenityMatchStatus != "" {
			row["amenity_match_status"] = d.AmenityMatchStatus
		}
	}
	return row
}

// Return only complete rows, with their own dates, links and fallback
// parameters. Never borrow the search dates for a shorter or shifted stay.
func (c *searchCapture) addOpenBNB(body, stay map[string]any, space int) string {
	m := c.openbnb
	if m == nil || space < 100 {
		return ""
	}
	if len(m.Metadata) > 0 {
		value, err := sanitizeStructured(m.Metadata)
		if err == nil && encodedSize(value)+100 < space {
			body["openbnb"] = value
			space -= encodedSize(value) + 16
		} else {
			body["detail_metadata_partial"] = true
			if cursor, ok := m.Metadata["next_cursor"].(string); ok && encodedSize(cursor)+180 < space {
				body["openbnb"] = map[string]any{"next_cursor": cursor}
				space -= encodedSize(cursor) + 48
			}
		}
	}
	n := len(m.Alternatives)
	if n == 0 {
		return ""
	}
	// Allow for the omission counter, summary and array delimiters.
	space -= 256
	var rows []any
	for _, h := range m.Alternatives {
		row := dateAlternative(h, stay)
		if row == nil {
			continue
		}
		clean, err := sanitizeStructured(row)
		if err != nil {
			continue
		}
		cost := encodedSize(clean) + detailIDBytes + 1
		if cost > space {
			continue
		}
		rows = append(rows, clean)
		space -= cost
	}
	if len(rows) > 0 {
		body["date_alternatives"] = rows
	}
	if len(rows) < n {
		body["date_alternatives_omitted"] = n - len(rows)
	}
	return fmt.Sprintf(" OpenBNB found %d stays on other dates. Showing %d in date_alternatives. Each price covers only that row's dates.", n, len(rows))
}

func openBNBOutputSchema(props map[string]any) {
	props["openbnb"] = map[string]any{"type": "object", "description": "OpenBNB pagination (next_cursor), sorting and filter diagnostics, including partial_stay_discovery when requested."}
	props["date_alternatives_omitted"] = schemaIntDesc("Additional stays on other dates omitted to fit this reply.")
	props["date_alternatives"] = schemaArrayDesc("Shorter or shifted OpenBNB stays, separate from exact results and monthly rentals. For get_details use the row's detail_id or its source_refs and its own detail_params.", map[string]any{"type": "object", "properties": map[string]any{
		"name": schemaString(), "hotel_id": schemaString(), "availability": schemaString(),
		"check_in": schemaString(), "check_out": schemaString(), "requested_check_in": schemaString(), "requested_check_out": schemaString(),
		"covered_requested_nights": schemaInt(), "nights": schemaInt(), "nightly_price": schemaNum(), "total_price": schemaNum(), "currency": schemaString(),
		"relaxed_amenities": schemaStringArray(), "detail_params": schemaObject(),
	}})
}
