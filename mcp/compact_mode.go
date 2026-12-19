package mcp

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/MikkoParkkola/trvl/internal/detailcache"
)

const maxCompactRows = 160

func supportsCompact(name string) bool {
	switch name {
	case "search_hotels", "search_accommodations", "search_flights", "search_ground", "search_cars":
		return true
	}
	return false
}

// Keep short summaries, including caveats about provisional prices and
// monthly stays. Expanded pages invalidate the old counts and pinned picks.
func compactContent(content []ContentBlock, body map[string]any, expanded bool) []ContentBlock {
	var summary string
	if !expanded {
		for _, b := range content {
			if b.Type == "text" && b.Annotations != nil && slices.Contains(b.Annotations.Audience, "user") && len(b.Text) <= 1600 {
				summary = b.Text
				break
			}
		}
	}
	if summary == "" {
		summary = fmt.Sprintf("Showing %d compact results. Check prices, provider coverage and warnings in structuredContent.", argInt(body, "count", 0))
	}
	var limits []string
	statuses, _ := body["provider_statuses"].([]any)
	for _, raw := range statuses {
		st, _ := raw.(map[string]any)
		id, retry := argString(st, "id"), argString(st, "retry_at")
		// Round trips prefix each provider with the leg or native strategy.
		if _, provider, ok := strings.Cut(id, ":"); ok {
			id = provider
		}
		if retry != "" && (id == "google_hotels" || id == "google_flights") {
			message := id + " paused until " + retry
			if !slices.Contains(limits, message) {
				limits = append(limits, message)
			}
		}
	}
	if len(limits) > 0 {
		summary += " " + strings.Join(limits, ". ") + "."
	}
	return pointerContentBlocks(summary + " Use get_details with detail_ids to open selected rows.")
}

// Keep fare units, itinerary legs, trip overrides, verification, warnings and
// unknown charges. The original card (including links) stays behind detail_id.
// Never promote a seller's claims to the whole property.
func compactSearchRow(row, params map[string]any) map[string]any {
	short := maps.Clone(row)
	for _, key := range []string{"booking_url", "provider_url", "source_refs", "description", "address", "lat", "lon", "confidence", "miles_earned", "image_url", "image_urls", "photos", "gallery", "reviews", "room_types", "amenities", "inventory_options", "book_direct", "segment_sources", "sources"} {
		delete(short, key)
	}
	if row["freshness"] == "live" {
		delete(short, "retrieved_at")
	}
	if row["currency"] == "USD" && reflect.DeepEqual(row["comparable_price"], row["price"]) {
		delete(short, "comparable_price")
	}
	if row["property_type"] == "unknown" {
		delete(short, "property_type")
	}
	if argFloat(row, "rating", -1) == 0 {
		delete(short, "rating")
		delete(short, "rating_scale")
	}
	for _, k := range []string{"stars", "review_count"} {
		if argInt(row, k, -1) == 0 {
			delete(short, k)
		}
	}
	// Discovery has already reduced source_details. Keep warnings for
	// amenities a provider relaxed, even when ratings duplicate the headline.
	if details, ok := row["source_details"].([]any); ok {
		var notes []any
		for _, raw := range details {
			d, _ := raw.(map[string]any)
			if d["relaxed_amenities"] != nil || d["amenity_match_status"] != nil {
				notes = append(notes, d)
			}
		}
		if len(notes) > 0 {
			short["source_details"] = notes
		} else {
			delete(short, "source_details")
		}
	}
	if list, ok := row["sources"].([]any); ok && len(list) > 0 {
		// Preserve seller-specific price warnings and party/availability
		// qualifiers even when the lowest nominal price is not comparable.
		quotes := make([]any, 0, len(list))
		for _, v := range list {
			q, ok := v.(map[string]any)
			if !ok {
				quotes = append(quotes, v)
				continue
			}
			s := maps.Clone(q)
			for _, k := range []string{"booking_url", "source_refs", "amenities", "book_direct", "rate_id", "confidence"} {
				delete(s, k)
			}
			if s["freshness"] == "live" {
				delete(s, "retrieved_at")
			}
			for _, k := range []string{"check_in", "check_out"} {
				if params[k] != nil && reflect.DeepEqual(s[k], params[k]) && reflect.DeepEqual(s["requested_"+k], params[k]) {
					delete(s, k)
					delete(s, "requested_"+k)
				}
			}
			for _, k := range []string{"adults", "rooms"} {
				if argInt(s, k, -1) == argInt(params, k, -2) {
					delete(s, k)
				}
			}
			for _, k := range []string{"price", "nightly_price", "total_price", "currency", "price_basis", "price_confidence", "price_scope", "price_derived", "comparable_price", "freshness", "price_provenance"} {
				if _, exists := s[k]; len(list) == 1 && exists && hasKey(row, k) && reflect.DeepEqual(s[k], row[k]) {
					delete(s, k)
				}
			}
			quotes = append(quotes, s)
		}
		short["sources"] = quotes
	}
	return short
}

// Fit a longer prefix of the ranked primary list. Keep its original rows
// until storePages subtracts that exact multiset and stores the remainder.
func (c *searchCapture) expandCompact(body map[string]any) {
	body["compact"] = true
	// Preserve alternative requests when no results were found.
	if argInt(body, "count", 0) > 0 {
		delete(body, "suggestions")
	}
	delete(body, "destination")
	delete(body, "hacks")
	for _, list := range c.lists {
		switch list.section {
		case "hotels", "flights", "offers":
		default:
			continue
		}
		current, _ := body[list.section].([]any)
		if list.n <= len(current) {
			continue
		}
		all, err := sanitizeStructured(list.rows())
		rows, ok := all.([]any)
		if err != nil || !ok {
			continue
		}
		rest := maps.Clone(body)
		delete(rest, list.section)
		// Reserve room for seller metadata, dates, provider cursors, tokens
		// and the content pointer. Secondary lists keep their normal slots.
		room := replyBudget - 3500 - encodedSize(rest) - encodedSize(c.stay)
		n := 0
		for _, item := range rows {
			row, ok := item.(map[string]any)
			if !ok || n == maxCompactRows {
				break
			}
			room -= encodedSize(compactSearchRow(row, c.stay)) + detailIDBytes + 2
			if row["monthly_option"] != nil {
				room -= encodedSize(c.stay) + 180
			}
			if room < 0 {
				break
			}
			n++
		}
		if n <= len(current) {
			continue
		}
		body[list.section], body["count"] = rows[:n], n
		omitted := list.n - n
		if c.tool == "search_accommodations" {
			omitted = argInt(body, "budget_omitted", list.n-len(current)) - (n - len(current))
			matched, bookable, priced := 0, 0, 0
			for _, v := range rows[:n] {
				r := v.(map[string]any)
				if r["criteria_matched"] == true {
					matched++
				}
				if r["booking_ready"] == true {
					bookable++
				}
				if r["final_trip_cost_ready"] == true {
					priced++
				}
			}
			body["matching_count"], body["booking_ready_count"], body["final_trip_cost_ready_count"] = matched, bookable, priced
		}
		delete(body, "budget_omitted")
		if omitted > 0 {
			body["budget_omitted"] = omitted
		}
	}
}

func (c *searchCapture) compactSections(body map[string]any) map[string][]any {
	originals := map[string][]any{}
	for _, k := range searchSections(c.category) {
		list, ok := body[k].([]any)
		if !ok {
			continue
		}
		originals[k] = list
		body[k] = compactList(list, c.stay)
	}
	return originals
}

func compactList(list []any, params map[string]any) []any {
	short := make([]any, len(list))
	for i, v := range list {
		short[i] = v
		if row, ok := v.(map[string]any); ok {
			short[i] = compactSearchRow(row, params)
		}
	}
	return short
}

// Disk pages hold the full records for later detail lookups. Combine whole
// adjacent pages only, so a token never jumps over an unreturned row.
func (p *resultPage) mergeCompactPages() {
	room := replyBudget - 1800 - encodedSize(p.Params)
	cost := func(rows []map[string]any) int {
		total := 0
		for _, row := range rows {
			total += encodedSize(compactSearchRow(row, p.Params)) + detailIDBytes + 2
		}
		return total
	}
	room -= cost(p.Rows)
	for room > 0 && p.Next != "" && len(p.Rows) < maxCompactRows {
		var next resultPage
		if !detailcache.Get(p.Next, &next) || !next.Compact || next.Section != p.Section || next.Tool != p.Tool || next.Captured != p.Captured || len(next.Rows) == 0 || len(next.Rows)+len(p.Rows) > maxCompactRows {
			break
		}
		room -= cost(next.Rows)
		if room < 0 {
			break
		}
		p.Rows = append(p.Rows, next.Rows...)
		p.Next = next.Next
	}
}
