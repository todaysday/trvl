package mcp

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

var searchRenderSections = map[string]bool{"hotels": true, "price_unverified": true, "offers": true, "candidates": true, "rejected_offers": true, "monthly_alternatives": true, "date_alternatives": true, "split_stays": true, "flights": true, "routes": true, "budget_unverified": true, "cabin_unverified": true}

// renderSearchContent keeps cards in exactly one response channel. The input is
// already sanitized and is never modified.
func renderSearchContent(tool string, compact bool, page map[string]any) ([]ContentBlock, map[string]any) {
	if !compact {
		count := page["count"]
		if count == nil {
			count = 0
		}
		summary := fmt.Sprintf("%s: count=%v", tool, count)
		summary += hotelMonthlyNote(argInt(page, "monthly_omitted", 0), nil)
		hotels, _ := page["hotels"].([]any)
		for _, item := range hotels {
			if row, ok := item.(map[string]any); ok && row["price_basis"] == "monthly" {
				summary += "; Monthly rentals show their monthly rent, not a nightly price."
				break
			}
		}
		for _, section := range sortedSearchKeys(page) {
			if rows, ok := page[section].([]any); ok && searchRenderSections[section] && len(rows) > 0 {
				summary += fmt.Sprintf("; %s=%d", section, len(rows))
			}
		}
		for _, key := range []string{"section", "page_count", "status", "warnings", "partial", "incomplete", "error"} {
			if value, ok := page[key]; ok && value != nil && searchCell(value) != "" {
				summary += "; " + key + "=" + searchCell(value)
			}
		}
		statuses, _ := page["provider_statuses"].([]any)
		for _, raw := range statuses {
			provider, _ := raw.(map[string]any)
			if status := argString(provider, "status"); status != "" && status != "ok" {
				summary += "; " + argString(provider, "id") + "=" + status
			}
		}
		if page["next_page_token"] != nil && page["next_page_token"] != "" {
			summary += "; next page available"
		} else {
			summary += "; no next page"
		}
		if page["page_unavailable"] == true {
			summary += "; page unavailable, results incomplete"
		}
		if page["truncated"] == true {
			summary += "; truncated, use get_details"
		}
		return []ContentBlock{{Type: "text", Text: summary, Annotations: &ContentAnnotation{Audience: []string{"user", "assistant"}}}}, page
	}
	currency := commonSearchCurrency(page)
	meta := make(map[string]any, len(page))
	var lines []string
	lines = append(lines, "tool="+cleanSearchCell(tool), "compact=true")
	if page["truncated"] == true {
		lines = append(lines, "note=Shortened card. Use get_details with detail_id.")
	}
	if page["page_unavailable"] == true {
		lines = append(lines, "note=Incomplete results. Narrow the search.")
	}
	if page["next_page_token"] == nil {
		lines = append(lines, "has_next_page=false")
	}
	keys := sortedSearchKeys(page)
	for _, k := range keys {
		if searchRenderSections[k] || k == "rows" || k == "compact" {
			continue
		}
		// Evidence can contain copies of individual offers; expose it only in text.
		if k == "evidence" {
			continue
		}
		meta[k] = page[k]
		lines = append(lines, cleanSearchCell(k)+"="+searchCell(page[k]))
	}
	meta["compact"] = true
	if currency != "" && page["currency"] == nil {
		meta["currency"] = currency
		lines = append(lines, "currency="+cleanSearchCell(currency))
	}
	tables := map[string][]map[string]any{}
	if evidence, ok := page["evidence"].([]any); ok {
		for _, raw := range evidence {
			item, ok := raw.(map[string]any)
			if !ok || item["property_name"] != nil || item["offer_id"] != nil || item["property_id"] != nil {
				continue
			}
			row := map[string]any{}
			for _, key := range []string{"provider", "status", "checked_at", "expires_at", "warnings", "detail_errors"} {
				if value, ok := item[key]; ok {
					row[key] = value
				}
			}
			if len(row) > 0 {
				tables["evidence"] = append(tables["evidence"], row)
			}
		}
	}
	for _, section := range keys {
		if !searchRenderSections[section] && section != "rows" {
			continue
		}
		name := section
		if section == "rows" {
			if s, ok := page["section"].(string); ok && s != "" {
				name = s
			}
		}
		rows, ok := page[section].([]any)
		if !ok {
			continue
		}
		for i, item := range rows {
			row, ok := item.(map[string]any)
			if !ok {
				row = map[string]any{"value": item}
			}
			flat := map[string]any{"id": i + 1}
			flattenSearchRow(name, i+1, "", 0, "", row, flat, tables)
			if currency != "" {
				delete(flat, "currency")
			}
			tables[name] = append(tables[name], flat)
		}
	}
	tableNames := make([]string, 0, len(tables))
	for name := range tables {
		tableNames = append(tableNames, name)
	}
	sort.Strings(tableNames)
	for _, name := range tableNames {
		lines = append(lines, renderSearchTable(name, tables[name])...)
	}
	return []ContentBlock{{Type: "text", Text: strings.Join(lines, "\n"), Annotations: &ContentAnnotation{Audience: []string{"user", "assistant"}}}}, meta
}

func sortedSearchKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

var searchWhitespace = strings.NewReplacer("\t", " ", "\r", " ", "\n", " ")

func cleanSearchCell(s string) string {
	return searchWhitespace.Replace(s)
}
func searchCell(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return cleanSearchCell(s)
	}
	if list, ok := v.([]any); ok {
		cleaned := make([]any, len(list))
		for i, value := range list {
			if str, ok := value.(string); ok {
				cleaned[i] = cleanSearchCell(str)
			} else {
				cleaned[i] = value
			}
		}
		v = cleaned
	}
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return cleanSearchCell(string(b))
}

func flattenSearchRow(section string, id int, parentTable string, parentSeq int, prefix string, in map[string]any, out map[string]any, tables map[string][]map[string]any) {
	for _, k := range sortedSearchKeys(in) {
		v := in[k]
		if k == "source_refs" {
			if refs, ok := v.([]any); ok {
				for _, raw := range refs {
					ref, ok := raw.(map[string]any)
					if !ok || ref["url"] == nil || ref["url"] == "" || ref["url"] == in["booking_url"] {
						continue
					}
					row := map[string]any{"id": id, "parent_section": section, "source": ref["source"], "source_url": ref["url"]}
					if parentTable != "" {
						row["parent_table"] = parentTable
						row["parent_seq"] = parentSeq
					}
					tables["source_links"] = append(tables["source_links"], row)
				}
			}
			continue
		}
		if k == "id" || (strings.HasSuffix(k, "_id") && k != "detail_id") || k == "details" || k == "gallery" || k == "image_url" || k == "description" || k == "image_urls" || k == "photos" || k == "reviews" || k == "price_history" || k == "price_calculation" {
			continue
		}
		key := k
		if prefix != "" {
			key = prefix + "_" + k
		}
		switch x := v.(type) {
		case map[string]any:
			flattenSearchRow(section, id, parentTable, parentSeq, key, x, out, tables)
		case []any:
			if len(x) > 0 {
				if _, ok := x[0].(map[string]any); ok {
					name := k
					if parentTable != "" {
						name = parentTable + "_" + key
					} else if k != "sources" && k != "legs" && k != "rooms" {
						name = section + "_" + key
					}
					for n, child := range x {
						m, ok := child.(map[string]any)
						if !ok {
							continue
						}
						row := map[string]any{"id": id, "seq": n + 1, "parent_section": section}
						if parentTable != "" {
							row["parent_table"] = parentTable
							row["parent_seq"] = parentSeq
						}
						flattenSearchRow(section, id, name, n+1, "", m, row, tables)
						tables[name] = append(tables[name], row)
					}
					continue
				}
			}
			out[key] = v
		default:
			out[key] = v
		}
	}
}

func renderSearchTable(name string, rows []map[string]any) []string {
	if len(rows) == 0 {
		return nil
	}
	columns := map[string]bool{}
	for _, r := range rows {
		for k, v := range r {
			if v != nil && searchCell(v) != "" && searchCell(v) != "[]" && searchCell(v) != "{}" {
				columns[k] = true
			}
		}
	}
	keys := make([]string, 0, len(columns))
	for k := range columns {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	// IDs lead each table, while all other columns remain deterministic.
	for i, k := range keys {
		if k == "id" {
			keys = append([]string{"id"}, append(keys[:i], keys[i+1:]...)...)
			break
		}
	}
	dicts := []string{}
	encoded := map[string][]string{}
	for i, key := range keys {
		if !searchDictionaryField(key) {
			continue
		}
		counts := map[string]int{}
		valid := true
		values := make([][]string, len(rows))
		for j, row := range rows {
			switch v := row[key].(type) {
			case string:
				if v != "" {
					values[j] = []string{cleanSearchCell(v)}
				}
			case []any:
				for _, raw := range v {
					if value, ok := raw.(string); ok {
						if value != "" {
							values[j] = append(values[j], cleanSearchCell(value))
						}
					} else {
						valid = false
					}
				}
			case nil:
			default:
				valid = false
			}
			for _, value := range values[j] {
				counts[value]++
			}
		}
		if !valid || len(counts) == 0 {
			continue
		}
		ordered := make([]string, 0, len(counts))
		for value := range counts {
			ordered = append(ordered, value)
		}
		sort.Slice(ordered, func(i, j int) bool {
			if counts[ordered[i]] != counts[ordered[j]] {
				return counts[ordered[i]] > counts[ordered[j]]
			}
			return ordered[i] < ordered[j]
		})
		ids := map[string]string{}
		dict := []string{"[" + name + "_" + key + "]", "id\tvalue"}
		for j, value := range ordered {
			ids[value] = strconv.Itoa(j + 1)
			dict = append(dict, ids[value]+"\t"+cleanSearchCell(value))
		}
		cells := make([]string, len(rows))
		oldSize, newSize := len(key), len(key)+len("_ids")+len(strings.Join(dict, "\n"))+1
		for j, row := range rows {
			oldSize += len(searchCell(row[key]))
			codes := make([]string, 0, len(values[j]))
			for _, value := range values[j] {
				codes = append(codes, ids[value])
			}
			cells[j] = strings.Join(codes, ",")
			newSize += len(cells[j])
		}
		if newSize < oldSize {
			encoded[key] = cells
			keys[i] = key + "_ids"
			dicts = append(dicts, dict...)
		}
	}
	result := append(dicts, "["+name+"]", strings.Join(keys, "\t"))
	for rowIndex, r := range rows {
		cells := make([]string, len(keys))
		for i, k := range keys {
			if strings.HasSuffix(k, "_ids") {
				if values, ok := encoded[strings.TrimSuffix(k, "_ids")]; ok {
					cells[i] = values[rowIndex]
					continue
				}
			}
			cells[i] = searchCell(r[k])
		}
		result = append(result, strings.Join(cells, "\t"))
	}
	return result
}

func searchDictionaryField(key string) bool {
	for _, part := range []string{"amenities", "provider", "supplier", "seller", "airline", "airport", "station", "class", "fare", "property_type", "accommodation_type", "district", "meal", "cancellation", "payment", "price_basis", "verification"} {
		if key == part || strings.HasSuffix(key, "_"+part) {
			return true
		}
	}
	return false
}

func commonSearchCurrency(page map[string]any) string {
	currency := ""
	found := false
	for section, value := range page {
		if !searchRenderSections[section] && section != "rows" {
			continue
		}
		rows, ok := value.([]any)
		if !ok {
			continue
		}
		for _, raw := range rows {
			row, ok := raw.(map[string]any)
			if !ok {
				return ""
			}
			value, ok := row["currency"].(string)
			if !ok || value == "" {
				return ""
			}
			if found && currency != value {
				return ""
			}
			currency = value
			found = true
		}
	}
	if existing, ok := page["currency"].(string); ok && existing != currency {
		return ""
	}
	return currency
}
