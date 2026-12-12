package mcp

import (
	"fmt"
	"maps"
	"slices"
)

// Fit the original envelopes first. If they do not fit, prefer a sample of
// each large array to dropping an entire source or its dated booking terms.
// Never cut a URL, a scalar price, or a structured row in half.
func compactDetail(v any, limit int) any {
	switch value := v.(type) {
	case []any:
		out := make([]any, 0, min(len(value), limit))
		for _, x := range value[:min(len(value), limit)] {
			out = append(out, compactDetail(x, limit))
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(value))
		for k, x := range value {
			out[k] = compactDetail(x, limit)
		}
		return out
	}
	return v
}

func detailReply(body map[string]any, status, message string, results []map[string]any) ([]ContentBlock, any, error) {
	body["status"] = status
	body["message"] = message
	if results != nil {
		body["results"] = results
	}
	reply := func(blocks []ContentBlock) int {
		return encodedSize(ToolCallResult{Content: blocks, StructuredContent: body})
	}
	blocks, err := buildAnnotatedContentBlocks(message, body)
	if err != nil {
		return nil, nil, err
	}
	if reply(blocks) < replyBudget {
		return blocks, body, nil
	}
	blocks = pointerContentBlocks(message)
	if reply(blocks) < replyBudget {
		return blocks, body, nil
	}
	body["truncated"] = true
	message += " Some data exceeds the response limit. Narrow to one source_ref to request it separately."
	body["message"] = message
	blocks = pointerContentBlocks(message)
	delete(body, "search_snapshot")
	if reply(blocks) < replyBudget {
		return blocks, body, nil
	}
	if len(results) > 0 {
		// Include provider comparisons, repeated reference URLs and other
		// metadata before dividing the remaining budget among detail bodies.
		envelopes := make([]map[string]any, len(results))
		for i, row := range results {
			envelopes[i] = maps.Clone(row)
			if _, ok := row["details"]; ok {
				envelopes[i]["details"] = map[string]any{}
				envelopes[i]["truncated"] = true
			}
		}
		body["results"] = envelopes
		available := max(0, replyBudget-reply(blocks)-64) / len(results)
		body["results"] = results
		for _, r := range results {
			raw, ok := r["details"]
			if !ok || encodedSize(raw) < available {
				continue
			}
			r["truncated"] = true
			tree, err := sanitizeStructured(raw)
			if err != nil {
				return nil, nil, err
			}
			for _, limit := range []int{40, 20, 10, 5, 2, 1} {
				r["details"] = compactDetail(tree, limit)
				if encodedSize(r["details"]) < available {
					break
				}
			}
			if encodedSize(r["details"]) >= available {
				// A large description or binary field can dominate even one row.
				obj, _ := r["details"].(map[string]any)
				keys := slices.Sorted(maps.Keys(obj))
				sizes := map[string]int{}
				for _, k := range keys {
					sizes[k] = encodedSize(obj[k])
				}
				slices.SortStableFunc(keys, func(a, b string) int { return sizes[b] - sizes[a] })
				for _, key := range keys {
					delete(obj, key)
					if encodedSize(obj) < available {
						break
					}
				}
			}
		}
	}
	if reply(blocks) >= replyBudget {
		return nil, nil, fmt.Errorf("detail reply exceeds 50 KB. Pass a single source_ref and detail_params")
	}
	return blocks, body, nil
}
