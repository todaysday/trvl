package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/MikkoParkkola/trvl/internal/detailcache"
)

const maxDetailBatch = 10

// Validate the shared envelope before any work. Each item keeps its own trip
// and can only narrow the source selection inherited from the wrapper.
func detailBatchArgs(args map[string]any) ([]map[string]any, error) {
	ids, hasIDs := args["detail_ids"]
	items, hasItems := args["items"]
	if hasIDs == hasItems {
		return nil, fmt.Errorf("choose either detail_ids or items")
	}
	for key := range args {
		switch key {
		case "items", "detail_ids", "sources", "force_refresh", "max_price_age", "stale_if_error":
		default:
			return nil, fmt.Errorf("put single lookup parameters inside items")
		}
	}
	if hasIDs {
		items = ids
	}
	raw, err := json.Marshal(items)
	var list []any
	if err != nil || json.Unmarshal(raw, &list) != nil || len(list) == 0 || len(list) > maxDetailBatch {
		return nil, fmt.Errorf("supply an array of 1 to %d lookups", maxDetailBatch)
	}
	out := make([]map[string]any, len(list))
	allowed := getDetailsTool().InputSchema.Properties
	for i, v := range list {
		if hasIDs {
			v = map[string]any{"detail_id": v}
		}
		obj, _ := v.(map[string]any)
		if len(obj) == 0 {
			continue
		}
		valid := true
		for k := range obj {
			if _, ok := allowed[k]; !ok || k == "items" || k == "detail_ids" {
				valid = false
				break
			}
		}
		if rawID, exists := obj["detail_id"]; exists {
			id, ok := rawID.(string)
			id = strings.TrimSpace(id)
			if !ok || len(id) == 0 || len(id) > 128 {
				valid = false
			}
			obj["detail_id"] = id
		}
		if !valid {
			continue
		}
		for _, key := range []string{"force_refresh", "max_price_age", "stale_if_error"} {
			if v, ok := args[key]; ok {
				if _, conflict := obj[key]; conflict {
					valid = false
					break
				}
				obj[key] = v
			}
		}
		if valid {
			out[i] = obj
		}
	}
	return out, nil
}

type detailJob struct {
	args   map[string]any
	result map[string]any
}

func (s *Server) runDetailJob(ctx context.Context, args map[string]any) (body map[string]any) {
	defer func() {
		if recover() != nil {
			body = map[string]any{"status": "error", "message": "Detail lookup failed."}
		}
	}()
	if len(args) == 0 {
		return map[string]any{"status": "error", "message": "Expected one valid lookup without nested batches or conflicting controls."}
	}
	// A stalled upstream must leave time for other cards and the aggregate reply.
	ctx, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	ctx, err := withRequestSources(ctx, args)
	if err != nil {
		return map[string]any{"status": "error", "message": err.Error()}
	}
	_, v, err := s.oneDetail(ctx, args)
	if ctx.Err() != nil && err != nil {
		return map[string]any{"status": "error", "reason": "timeout", "message": "Detail lookup did not finish."}
	}
	if err != nil {
		return map[string]any{"status": "error", "message": err.Error()}
	}
	tree, err := sanitizeStructured(v)
	result, ok := tree.(map[string]any)
	if err != nil || !ok {
		return map[string]any{"status": "error", "message": "Could not read detail result."}
	}
	return result
}

func (s *Server) batchDetails(ctx context.Context, args map[string]any) ([]ContentBlock, any, error) {
	list, err := detailBatchArgs(args)
	if err != nil {
		return nil, nil, err
	}
	if _, err := detailcache.WithPricePolicy(ctx, args); err != nil {
		return nil, nil, err
	}
	jobs := make(map[string]*detailJob)
	order := make([]*detailJob, len(list))
	queue := make(chan *detailJob, len(list))
	for i, arg := range list {
		key, _ := json.Marshal(arg)
		j := jobs[string(key)]
		if j == nil {
			j = &detailJob{args: arg}
			jobs[string(key)] = j
			queue <- j
		}
		order[i] = j
	}
	close(queue)
	// One public tool slot for the whole batch. The workers call the same
	// single-item implementation directly, without re-entering the semaphore.
	var wg sync.WaitGroup
	for range min(3, len(jobs)) {
		wg.Go(func() {
			for job := range queue {
				if ctx.Err() != nil {
					return
				}
				job.result = s.runDetailJob(ctx, job.args)
			}
		})
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	rows := make([]map[string]any, len(list))
	ok, partial := 0, false
	for i, j := range order {
		row := maps.Clone(j.result)
		row["index"] = i
		if id := argString(j.args, "detail_id"); id != "" {
			row["detail_id"] = id
		}
		switch row["status"] {
		case "ok":
			ok++
		case "partial":
			partial = true
		}
		rows[i] = row
	}
	status := "error"
	if ok == len(rows) {
		status = "ok"
	} else if ok > 0 || partial {
		status = "partial"
	}
	return detailBatchReply(rows, status, ok, len(jobs))
}

// Preserve the shape of each complete single response whenever possible.
// First remove bulky decorations, then samples. Never present a cut price,
// a half itinerary or a hidden provider error as a complete result.
func detailBatchReply(rows []map[string]any, status string, ok, unique int) ([]ContentBlock, any, error) {
	body := map[string]any{"status": status, "items": rows, "count": len(rows), "ok_count": ok, "unique_count": unique}
	msg := fmt.Sprintf("Details for %d entries. %d succeeded. Inspect each status. A search_snapshot is the original result.", len(rows), ok)
	content := pointerContentBlocks(msg)
	size := func() int { return encodedSize(ToolCallResult{Content: content, StructuredContent: body}) }
	if size() < replyBudget {
		if blocks, err := buildAnnotatedContentBlocks(msg, body); err == nil && encodedSize(ToolCallResult{Content: blocks, StructuredContent: body}) < replyBudget {
			return blocks, body, nil
		}
		return content, body, nil
	}
	body["truncated"] = true
	content = pointerContentBlocks(msg + " Some items were shortened. Request a truncated item individually for its full reply.")
	// Give small responses their actual cost and divide the balance among large ones.
	budget := (replyBudget - 1200) / len(rows)
	room, n := replyBudget-1200, len(rows)
	for _, row := range rows {
		if cost := encodedSize(row) + 1; cost <= budget {
			room -= cost
			n--
		}
	}
	if n > 0 {
		budget = room / n
	}
	for i, row := range rows {
		if encodedSize(row)+1 <= budget {
			continue
		}
		rows[i] = fitDetailItem(row, budget-1)
	}
	if size() >= replyBudget {
		return nil, nil, fmt.Errorf("detail batch exceeds the response limit")
	}
	return content, body, nil
}

func fitDetailItem(row map[string]any, limit int) map[string]any {
	slim := maps.Clone(row)
	slim["truncated"] = true
	if slim["results"] != nil {
		delete(slim, "search_snapshot")
	}
	if encodedSize(slim) <= limit {
		return slim
	}
	// Work on a separate tree so deduplicated items cannot mutate each other.
	if results, ok := slim["results"].([]any); ok {
		stripped := make([]any, len(results))
		for i, value := range results {
			r, _ := value.(map[string]any)
			if r == nil {
				stripped[i] = value
				continue
			}
			r = maps.Clone(r)
			if details, ok := r["details"].(map[string]any); ok {
				d := maps.Clone(details)
				for _, k := range []string{"images", "photos", "image_urls", "gallery", "reviews", "nearby", "description", "amenities"} {
					delete(d, k)
				}
				if listing, ok := d["listing"].(map[string]any); ok {
					v := maps.Clone(listing)
					for _, k := range []string{"images", "photos", "image_urls", "description", "amenities", "reviews", "gallery"} {
						delete(v, k)
					}
					d["listing"] = v
				}
				r["details"] = d
				r["truncated"] = true
			}
			stripped[i] = r
		}
		slim["results"] = stripped
	}
	if encodedSize(slim) <= limit {
		return slim
	}
	// Sample only arrays of independent choices. Do not trim itinerary
	// segments, a charge breakdown, warnings or verification flags.
	if results, ok := slim["results"].([]any); ok {
		for _, n := range []int{10, 5, 2, 1} {
			for _, value := range results {
				result, _ := value.(map[string]any)
				details, _ := result["details"].(map[string]any)
				for _, key := range []string{"offers", "prices", "room_types", "rooms", "sellers", "partners", "rates", "roomTypes"} {
					if choices, ok := details[key].([]any); ok && len(choices) > n {
						details[key] = choices[:n]
					}
				}
			}
			if encodedSize(slim) <= limit {
				return slim
			}
		}
	}
	for _, key := range []string{"provider_comparison", "source_refs", "search_snapshot", "message", "results", "verification_summary", "unsupported_sources", "detail_params"} {
		delete(slim, key)
		if encodedSize(slim) <= limit {
			return slim
		}
	}
	return slim
}
