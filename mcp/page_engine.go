package mcp

import (
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/MikkoParkkola/trvl/internal/detailcache"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

type pageRow struct {
	section string
	row     map[string]any
	entry   map[string]any
	order   int
}
type savedSearchPage struct {
	Version int      `json:"version"`
	Chunks  []string `json:"chunks"`
}

func pageKey(prefix string) (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(b[:]), nil
}

// Save a logical page in bounded physical records. Publish its manifest last.
func saveSearchPage(key string, page map[string]any) bool {
	data, err := json.Marshal(page)
	if err != nil {
		return false
	}
	var chunks []string
	var items []detailcache.Item
	for len(data) > 0 {
		n := min(len(data), 30000)
		id, err := pageKey("p_")
		if err != nil {
			return false
		}
		chunks = append(chunks, id)
		items = append(items, detailcache.Item{Key: id, Value: data[:n]})
		data = data[n:]
	}
	for _, ok := range detailcache.PutMany(items...) {
		if !ok {
			return false
		}
	}
	return detailcache.Put(key, savedSearchPage{Version: 1, Chunks: chunks})
}
func loadSearchPage(key string) (map[string]any, bool) {
	var manifest savedSearchPage
	if !detailcache.Get(key, &manifest) || manifest.Version != 1 || len(manifest.Chunks) == 0 {
		return nil, false
	}
	var data []byte
	for _, id := range manifest.Chunks {
		var part []byte
		if !detailcache.Get(id, &part) {
			return nil, false
		}
		data = append(data, part...)
	}
	var page map[string]any
	if json.Unmarshal(data, &page) != nil {
		return nil, false
	}
	return page, true
}

func (c *searchCapture) renderSearchPages(body map[string]any) ([]ContentBlock, any, error) {
	params, ok := body["detail_params"].(map[string]any)
	if !ok {
		params = map[string]any{"category": string(c.category)}
		body["detail_params"] = params
	}
	now := time.Now().UTC().Format(time.RFC3339)
	var rows []pageRow
	for _, section := range append(searchSections(c.category), "split_stays") {
		all, _ := body[section].([]any)
		delete(body, section)
		for _, v := range all {
			row, ok := v.(map[string]any)
			if !ok {
				return nil, nil, fmt.Errorf("invalid %s search row", section)
			}
			if details, ok := row["source_details"].([]any); ok {
				for _, item := range details {
					if source, ok := item.(map[string]any); ok {
						delete(source, "details")
					}
				}
			}
			rows = append(rows, pageRow{section: section, row: row, order: len(rows)})
		}
	}
	firstLimit := len(rows)
	if c.tool == "search_hotels" || c.tool == "search_flights" {
		primary := "hotels"
		if c.tool == "search_flights" {
			primary = "flights"
		}
		var pinned, other []pageRow
		index := 0
		for _, row := range rows {
			if row.section == primary {
				if c.pinned[index] {
					pinned = append(pinned, row)
				} else {
					other = append(other, row)
				}
				index++
			} else {
				other = append(other, row)
			}
		}
		rows = append(pinned, other...)
	}
	if c.tool == "search_ground" {
		rows, firstLimit = groundPageOrder(rows, c.explicitOrder)
	}
	// Reserve stable IDs before sizing. Persist details only when their page is read.
	for i := range rows {
		r := &rows[i]
		p := params
		if v, ok := r.row["detail_params"].(map[string]any); ok {
			p = v
		}
		refs := r.row["source_refs"]
		if refs == nil {
			if derived := c.references(r.row); len(derived) > 0 {
				refs, _ = sanitizeStructured(derived)
				r.row["source_refs"] = refs
			}
		}
		snapshot := c.snapshotWithProperty(r.row)
		if encodedSize(snapshot) > 48000 {
			short := map[string]any{}
			for _, k := range []string{"name", "property_name", "title", "hotel_id", "provider", "booking_url", "price", "total_price", "currency", "location"} {
				if v, ok := snapshot[k]; ok && encodedSize(v) < 4096 {
					short[k] = v
				}
			}
			snapshot = short
		}
		r.entry = map[string]any{"detail_params": p, "search_snapshot": snapshot, "captured_at": now, "source_refs": refs}
		if encodedSize(r.entry) > 64000 {
			delete(r.entry, "source_refs")
		}
		id, err := pageKey("d_")
		if err != nil {
			return nil, nil, err
		}
		r.row["detail_id"] = id
	}

	body["compact"] = c.compact
	// Physical cache entries and response pages have independent sizes.
	var pages []map[string]any
	for start := 0; ; {
		saved := start > 0
		limit := min(len(rows), start+256) // leave cache slots for continuation chunks and previous cards
		if !saved {
			limit = min(limit, firstLimit)
		} else {
			for i := start + 1; i < limit; i++ {
				if rows[i].section != rows[start].section {
					limit = i
					break
				}
			}
		}
		build := func(end int, short bool) map[string]any {
			page := maps.Clone(body)
			if saved {
				page["status"] = "ok"
				page["search_tool"] = c.tool
				page["section"] = rows[start].section
				page["captured_at"] = now
				page["from_snapshot"] = true
			}
			if end < len(rows) {
				page["next_page_token"] = "p_00000000000000000000000000000000"
			}
			visible := rows[start:end]
			if !saved && (len(c.pinned) > 0 || c.tool == "search_ground") {
				visible = slices.Clone(visible)
				slices.SortFunc(visible, func(a, b pageRow) int { return cmp.Compare(a.order, b.order) })
			}
			for _, r := range visible {
				row := r.row
				if short {
					row = shortSearchCard(row)
					page["truncated"] = true
				}
				list, _ := page[r.section].([]any)
				page[r.section] = append(list, row)
			}
			updatePageCounts(page, c.tool, saved)
			selectPageEvidence(page, visible)
			if !saved {
				markOmissions(page, rows[end:])
			}
			return page
		}
		fits := func(page map[string]any) bool {
			content, structured := renderSearchContent(c.tool, c.compact, page)
			return c.pageFits(content, structured, saved)
		}
		// Probe whole prefixes. Each selected candidate is measured, even when
		// dictionary selection or a disappearing continuation changes the size.
		end := limit
		page := build(end, false)
		if !fits(page) {
			lo, hi := start, limit
			for lo+1 < hi {
				mid := lo + (hi-lo)/2
				candidate := build(mid, false)
				if fits(candidate) {
					lo = mid
					page = candidate
				} else {
					hi = mid
				}
			}
			end = lo
			if end == start {
				if start == len(rows) {
					return nil, nil, fmt.Errorf("search metadata exceeds response limit")
				}
				end++
				page = build(end, true)
				if !fits(page) {
					return nil, nil, fmt.Errorf("search metadata exceeds response limit")
				}
			}
		}
		entries := map[string]any{}
		for _, r := range rows[start:end] {
			entries[argString(r.row, "detail_id")] = r.entry
		}
		page["_detail_entries"] = entries
		pages = append(pages, page)
		if !saved && c.tool == "search_ground" {
			slices.SortFunc(rows[end:], func(a, b pageRow) int { return cmp.Compare(a.order, b.order) })
		}
		if end == len(rows) {
			break
		}
		start = end
	}
	keys := make([]string, len(pages))
	for i := 1; i < len(pages); i++ {
		key, err := pageKey("p_")
		if err != nil {
			return nil, nil, err
		}
		keys[i] = key
	}
	for i := len(pages) - 1; i >= 0; i-- {
		if i+1 < len(pages) {
			pages[i]["next_page_token"] = keys[i+1]
		} else {
			delete(pages[i], "next_page_token")
		}
		if i > 0 && !saveSearchPage(keys[i], pages[i]) {
			delete(pages[i-1], "next_page_token")
			pages[i-1]["page_unavailable"] = true
			pages = pages[:i]
		}
	}
	if !persistPageDetails(pages[0]) {
		if pages[0]["truncated"] == true {
			return nil, nil, fmt.Errorf("search detail snapshot unavailable")
		}
		pages[0]["detail_metadata_partial"] = true
		for section := range searchRenderSections {
			list, _ := pages[0][section].([]any)
			for _, item := range list {
				delete(item.(map[string]any), "detail_id")
			}
		}
	}
	content, structured := renderSearchContent(c.tool, c.compact, publicPage(pages[0]))
	if !c.pageFits(content, structured, false) {
		return nil, nil, fmt.Errorf("search response exceeds limit")
	}
	return content, structured, nil
}

func updatePageCounts(page map[string]any, tool string, saved bool) {
	main := map[string]string{"search_hotels": "hotels", "search_accommodations": "offers", "search_flights": "flights", "search_ground": "routes", "search_cars": "offers"}[tool]
	if page["compact"] == false && page[main] == nil {
		page[main] = []any{}
	}
	rows, _ := page[main].([]any)
	page["count"] = len(rows)
	if tool == "search_accommodations" {
		matching, booking, final := 0, 0, 0
		for _, raw := range rows {
			row, _ := raw.(map[string]any)
			if row["criteria_matched"] == true {
				matching++
			}
			if row["booking_ready"] == true {
				booking++
			}
			if row["final_trip_cost_ready"] == true {
				final++
			}
		}
		page["matching_count"] = matching
		page["booking_ready_count"] = booking
		page["final_trip_cost_ready_count"] = final
	}
	if saved {
		section, _ := page["section"].(string)
		r, _ := page[section].([]any)
		page["page_count"] = len(r)
	}
}

func (c *searchCapture) pageFits(content []ContentBlock, body any, saved bool) bool {
	if saved {
		return searchResultFits(content, body, c.compact)
	}
	return c.fits(content, body, c.compact)
}

func publicPage(page map[string]any) map[string]any {
	out := make(map[string]any, len(page))
	for k, v := range page {
		if k != "_detail_entries" {
			out[k] = v
		}
	}
	return out
}
func persistPageDetails(page map[string]any) bool {
	entries, _ := page["_detail_entries"].(map[string]any)
	items := make([]detailcache.Item, 0, len(entries))
	for id, entry := range entries {
		items = append(items, detailcache.Item{Key: id, Value: entry})
	}
	for _, ok := range detailcache.PutMany(items...) {
		if !ok {
			return false
		}
	}
	return true
}

func shortSearchCard(row map[string]any) map[string]any {
	short := map[string]any{"detail_id": row["detail_id"], "truncated": true}
	for _, k := range []string{"name", "property_name", "vehicle_name", "title", "type", "provider", "duration", "stops", "price", "total_price", "currency", "criteria_matched", "booking_ready", "final_trip_cost_ready"} {
		if v, ok := row[k]; ok && encodedSize(v) < 1024 {
			short[k] = v
		}
	}
	return short
}

func markOmissions(page map[string]any, remaining []pageRow) {
	hidden := map[string]int{}
	omitted := 0
	for _, r := range remaining {
		switch r.section {
		case "routes":
			hidden[argString(r.row, "type")]++
		case "monthly_alternatives", "date_alternatives":
			k := r.section + "_omitted"
			page[k] = argInt(page, k, 0) + 1
		case "hotels", "offers", "rejected_offers", "flights":
			omitted++
		}
	}
	if len(hidden) > 0 {
		page["hidden_by_type"] = hidden
	}
	if omitted > 0 {
		page["budget_omitted"] = omitted
	}
}

func selectPageEvidence(page map[string]any, rows []pageRow) {
	evidence, _ := page["evidence"].([]any)
	if len(evidence) == 0 {
		return
	}
	ids := map[string]bool{}
	for _, r := range rows {
		if r.section == "offers" || r.section == "rejected_offers" {
			ids[argString(r.row, "offer_id")] = true
		}
	}
	delete(page, "evidence")
	var included []any
	for _, raw := range evidence {
		e, _ := raw.(map[string]any)
		if id := argString(e, "offer_id"); id == "" || ids[id] {
			included = append(included, raw)
		}
	}
	if len(included) > 0 {
		page["evidence"] = included
	}
}

// Probe balanced prefixes so a rich outbound list cannot displace all return routes.
// Restore the original order after selecting the first page.
func groundPageOrder(rows []pageRow, explicit bool) ([]pageRow, int) {
	var first, later []pageRow
	for _, section := range searchSections(sources.Ground) {
		var dirs []string
		groups := map[string][]pageRow{}
		for _, r := range rows {
			if r.section != section {
				continue
			}
			dir := argString(r.row, "direction")
			if groups[dir] == nil {
				dirs = append(dirs, dir)
			}
			groups[dir] = append(groups[dir], r)
		}
		for _, dir := range dirs {
			group := groups[dir]
			if !explicit {
				seen := map[string]bool{}
				var lead, rest []pageRow
				for _, r := range group {
					mode := argString(r.row, "type")
					if !seen[mode] {
						lead = append(lead, r)
						seen[mode] = true
					} else {
						rest = append(rest, r)
					}
				}
				group = append(lead, rest...)
			}
			n := min(groundRowsPerDirection, len(group))
			groups[dir] = group[:n]
			later = append(later, group[n:]...)
		}
		for i := 0; i < groundRowsPerDirection; i++ {
			for _, dir := range dirs {
				if i < len(groups[dir]) {
					first = append(first, groups[dir][i])
				}
			}
		}
	}
	return append(first, later...), len(first)
}
