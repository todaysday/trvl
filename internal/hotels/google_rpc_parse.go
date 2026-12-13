// Google Hotels list and detail entries. Protocol adapted from ghotels.
// See GOOGLE_HOTELS_LICENSE.txt for attribution and license.
package hotels

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/jsonutil"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

func googleRPCAt(v any, path ...int) any      { return jsonutil.NavigateArray(v, path...) }
func googleRPCText(v any, path ...int) string { return jsonutil.StringValue(googleRPCAt(v, path...)) }
func googleRPCNumber(v any, path ...int) float64 {
	switch n := googleRPCAt(v, path...).(type) {
	case float64:
		return n
	case int:
		return float64(n)
	}
	return 0
}

// Stop descending a branch once its structure has been recognized. Google's
// response groups can contain both lists and numbered objects.
func googleRPCWalk(v any, depth int, visit func(any) bool) {
	if depth > 32 || visit(v) {
		return
	}
	switch node := v.(type) {
	case []any:
		for _, item := range node {
			googleRPCWalk(item, depth+1, visit)
		}
	case map[string]any:
		for _, key := range slices.Sorted(maps.Keys(node)) {
			googleRPCWalk(node[key], depth+1, visit)
		}
	}
}

func googleRPCFind(v any) [][]any {
	var entries [][]any
	googleRPCWalk(v, 0, func(item any) bool {
		entry, ok := item.([]any)
		if !ok || len(entry) < 20 || googleRPCText(entry, 1) == "" || (googleRPCText(entry, 9) == "" && googleRPCText(entry, 20) == "") {
			return false
		}
		coords, _ := googleRPCAt(entry, 2, 0).([]any)
		if len(coords) != 2 {
			return false
		}
		lat, latOK := coords[0].(float64)
		lon, lonOK := coords[1].(float64)
		if !latOK || !lonOK || lat < -90 || lat > 90 || lon < -180 || lon > 180 {
			return false
		}
		entries = append(entries, entry)
		return true
	})
	return entries
}

var googleRPCKGMID = regexp.MustCompile(`/[gm]/[A-Za-z0-9_-]+`)

func googleRPCRefs(entry []any) (string, []models.SourceRef) {
	var refs []models.SourceRef
	add := func(namespace, id string) {
		refs = append(refs, models.SourceRef{Source: "google_hotels", Namespace: namespace, ID: id})
	}
	key := googleRPCText(entry, 20)
	var kgmid, primary string
	if ValidGoogleEntityKey(key) {
		add(GoogleEntityNamespace, key)
		primary = key
		raw, _ := base64.RawURLEncoding.DecodeString(strings.TrimRight(key, "="))
		kgmid = string(googleRPCKGMID.Find(raw))
	}
	if fid := googleRPCText(entry, 9); models.IsGoogleHotelID(fid) {
		primary = fid
		add("google_hotel_id", fid)
	} else if models.IsGoogleHotelID(kgmid) {
		primary = kgmid
		add("google_hotel_id", kgmid)
	}
	if kgmid != "" {
		add("google_kgmid", kgmid)
	}
	if id := googleRPCText(entry, 25); id != "" {
		if _, err := strconv.ParseUint(id, 10, 64); err == nil {
			add("google_numeric_id", id)
		}
	}
	return primary, refs
}

// Availability is explicit on this route. A mention in the description or
// a false availability flag never satisfies an amenity filter.
func googleRPCAvailable(block any) []string {
	found := map[string]bool{}
	googleRPCWalk(block, 0, func(item any) bool {
		available, ok := googleRPCAt(item, 0).(bool)
		if !ok {
			return false
		}
		if available {
			id := googleRPCNumber(item, 1)
			for code, wire := range googleRPCAmenities {
				if id == float64(wire) {
					found[sources.CanonicalAmenity(code)] = true
					break
				}
			}
		}
		return true
	})
	return slices.Sorted(maps.Keys(found))
}

func googleRPCImages(entry []any) []string {
	var urls []string
	googleRPCWalk([]any{googleRPCAt(entry, 12), googleRPCAt(entry, 5)}, 0, func(item any) bool {
		if len(urls) >= 10 {
			return true
		}
		if s, ok := item.(string); ok && (strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://")) && !slices.Contains(urls, s) {
			urls = append(urls, s)
		}
		return false
	})
	return urls
}

func googleRPCCategories(node []any) map[string]float64 {
	labels := []string{"", "location", "rooms", "service", "cleanliness", "value"}
	if len(node) < 3 || len(node) > 5 {
		return nil
	}
	scores := map[string]float64{}
	for _, item := range node {
		pair, _ := item.([]any)
		id := int(googleRPCNumber(pair, 0))
		score, err := strconv.ParseFloat(googleRPCText(pair, 1), 64)
		if len(pair) != 2 || id < 1 || id >= len(labels) || err != nil || !(score >= 0 && score <= 5) {
			return nil
		}
		scores[labels[id]] = score
	}
	return scores
}

func googleRPCMetadata(entry []any) map[string]any {
	out := map[string]any{}
	if label := googleRPCText(entry, 3, 0); label != "" {
		out["star_class_label"] = label
	}
	triples, _ := googleRPCAt(entry, 7, 1, 0).([]any)
	histogram := map[int]int{}
	for _, t := range triples {
		star, count := int(googleRPCNumber(t, 0)), int(googleRPCNumber(t, 2))
		if star >= 1 && star <= 5 && googleRPCAt(t, 2) != nil && count >= 0 {
			histogram[star] = count
		}
	}
	if len(histogram) > 0 {
		out["rating_histogram"] = histogram
	}
	var nearby []map[string]any
	isTime := func(s string) bool { return strings.Contains(s, "AM") || strings.Contains(s, "PM") }
	googleRPCWalk(googleRPCAt(entry, 2), 0, func(item any) bool {
		node, ok := item.([]any)
		if !ok {
			return false
		}
		if out["rating_categories"] == nil {
			if scores := googleRPCCategories(node); scores != nil {
				out["rating_categories"] = scores
				return true
			}
		}
		first, second := googleRPCText(node, 0), googleRPCText(node, 1)
		if len(node) == 2 && isTime(first) && isTime(second) && out["check_in_time"] == nil {
			out["check_in_time"], out["check_out_time"] = first, second
			return true
		}
		duration := googleRPCText(node, 2, 0, 1)
		if len(nearby) < 20 && len(node) >= 3 && first != "" && node[1] == nil && googleRPCAt(node, 2, 0, 0) != nil && duration != "" {
			modes := []string{"walk", "drive", "transit", "bike"}
			mode := int(googleRPCNumber(node, 2, 0, 0))
			place := map[string]any{"name": first, "distance_text": duration}
			if mode >= 0 && mode < len(modes) {
				place["travel_mode"] = modes[mode]
			}
			if parts := strings.Fields(duration); len(parts) == 2 && strings.HasPrefix(parts[1], "min") {
				if mins, err := strconv.Atoi(parts[0]); err == nil && mins >= 0 {
					place["duration_minutes"] = mins
				}
			}
			nearby = append(nearby, place)
			return true
		}
		return false
	})
	if len(nearby) > 0 {
		out["nearby"] = nearby
	}
	return out
}

func googleRPCDate(v any) string {
	date := fmt.Sprintf("%04d-%02d-%02d", int(googleRPCNumber(v, 0)), int(googleRPCNumber(v, 1)), int(googleRPCNumber(v, 2)))
	if _, err := time.Parse(time.DateOnly, date); err != nil {
		return ""
	}
	return date
}

func googleRPCRow(entry []any, opts HotelSearchOptions) models.HotelResult {
	h := parseOrganicHotel(entry, "")
	h.HotelID, h.SourceRefs = googleRPCRefs(entry)
	h.Rating = googleRPCNumber(entry, 7, 0, 0)
	if h.Rating > 0 && h.Rating <= 5 {
		h.RatingScale = 5
	} else {
		h.Rating = 0
	}
	if h.Stars < 0 || h.Stars > 5 {
		h.Stars = 0
	}
	h.Amenities = googleRPCAvailable(googleRPCAt(entry, 10))
	h.Address = googleRPCText(entry, 2, 1, 0, 0, 0)
	if googleRPCPropertyType(opts.PropertyType) == 2 {
		h.PropertyType = "vacation_rental"
	}
	images := googleRPCImages(entry)
	if len(images) > 0 {
		h.ImageURL = images[0]
	}
	detail := models.HotelSourceDetails{Source: "google_hotels", Description: h.Description, Amenities: h.Amenities, ImageURLs: images}
	if h.Rating > 0 {
		detail.Rating, detail.RatingScale = &h.Rating, &h.RatingScale
	}
	if h.ReviewCount > 0 {
		detail.ReviewCount = &h.ReviewCount
	}
	if metadata := googleRPCMetadata(entry); len(metadata) > 0 {
		detail.Details, _ = json.Marshal(metadata)
	}
	h.SourceDetails = []models.HotelSourceDetails{detail}

	// Only [6][2][1] belongs to this hotel. [6][1][0] can be the same
	// search-wide budget on every entry, including sold-out properties.
	if h.Price <= 0 || h.Currency == "" {
		reason := "google_currency_missing"
		if h.Price <= 0 {
			reason = googleMissingRateReason(entry)
		}
		h.PriceWarnings = []string{reason}
		// The empty row has no quote to carry the echoes. Preserve any
		// conflict so a different stay cannot be supplemented from HTML.
		if opts.CheckIn != "" && opts.CheckOut != "" && !googleEntityWindow(entry, opts) {
			h.PriceWarnings = append(h.PriceWarnings, "google_dates_mismatch")
		}
		if cur := googleRPCText(entry, 6, 1, 3); cur != "" && opts.Currency != "" && !strings.EqualFold(cur, opts.Currency) {
			h.PriceWarnings = append(h.PriceWarnings, "google_currency_mismatch")
		}
		h.Price = 0
		return h
	}
	adults, rooms := hotelAdults(opts), 1
	q := models.PriceSource{
		Provider: "google_hotels", SourceRefs: h.SourceRefs, Price: h.Price, Currency: h.Currency,
		PriceBasis: models.PriceBasisLeadIn, PriceConfidence: models.PriceConfidenceUnverified,
		RequestedCheckIn: opts.CheckIn, RequestedCheckOut: opts.CheckOut,
		CheckIn: googleRPCDate(googleRPCAt(entry, 6, 1, 4, 0)), CheckOut: googleRPCDate(googleRPCAt(entry, 6, 1, 4, 1)),
		Adults: &adults, Rooms: &rooms, ChildrenAges: slices.Clone(opts.ChildrenAges),
		RetrievedAt: time.Now().UTC(), Warnings: []string{models.PriceWarningUnknownHotelUnit},
	}
	h.PriceBasis, h.PriceConfidence, h.HeadlineProvider = q.PriceBasis, q.PriceConfidence, q.Provider
	h.Sources = []models.PriceSource{q}
	return h
}
