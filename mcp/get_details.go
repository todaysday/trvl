package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"sync"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
	"github.com/MikkoParkkola/trvl/internal/travelmcp"
)

func getDetailsTool() ToolDef {
	return ToolDef{
		Name: "get_details", Title: "Inspect a search result",
		Description: "Inspect one result using its detail_id or its source_refs and the search response's detail_params. For a single OpenBNB property, supply source_ref with source=openbnb and its numeric id or full Airbnb /rooms/ URL. Omit both dates to read listing information without a stay quote. Dates and guest counts in the URL apply unless explicitly overridden. After 10 minutes of inactivity or eviction, retry an expired ID with the original references and trip parameters. By default request all available details for this property from the supported channels, including offers, policies, photos and review samples where available. Restrict sources to inspect a particular channel. search_snapshot records the original result only. Transport without a detail endpoint returns unsupported and never repeats a broad search.",
		InputSchema: InputSchema{Type: "object", Properties: map[string]Property{
			"detail_id":     {Type: "string", Description: "Opaque short-lived ID from one search result. Use alone or with sources."},
			"source_refs":   {Type: "array", Items: &Property{Type: "object"}, Description: "Copy all source_refs from a single result, preserving source, id, url, namespace and kind."},
			"source_ref":    {Type: "object", Description: "One original reference instead of source_refs, for a specific property."},
			"sources":       {Type: "array", Items: &Property{Type: "string"}, Description: "Optional channel IDs from providers_list. Never seller names."},
			"detail_params": {Type: "object", Description: "Copy this object from the search response when using original references."},
			"category":      {Type: "string", Description: "hotels (default), flights, ground or cars. May also come from detail_params."},
			"check_in":      {Type: "string", Description: "Hotel check-in YYYY-MM-DD."},
			"check_out":     {Type: "string", Description: "Hotel check-out YYYY-MM-DD."},
			"adults":        {Type: "integer", Description: "Number of adults. OpenBNB uses the listing URL or its own default when omitted."},
			"infants":       {Type: "integer", Description: "OpenBNB only. Nonnegative infant count, separate from children_ages."},
			"pets":          {Type: "integer", Description: "OpenBNB only. Nonnegative number of pets."},
			"rooms":         {Type: "integer", Description: "Number of rooms, default 1."},
			"children_ages": {Type: "array", Items: &Property{Type: "integer"}, Description: "Child ages, one per child."},
		}},
		OutputSchema: map[string]any{"type": "object", "properties": map[string]any{
			"status":  schemaStringDesc("ok, partial, error, unsupported, ambiguous or expired"),
			"message": schemaString(), "detail_params": schemaObject(), "source_refs": schemaArray(sourceReferenceSchema()),
			"search_snapshot": schemaObject(), "captured_at": schemaStringDesc("Original search time, not a quote refresh."),
			"truncated":           schemaBool(),
			"unsupported_sources": schemaStringArrayDesc("Channels without a direct lookup for this card."),
			"results": schemaArray(map[string]any{"type": "object", "properties": map[string]any{
				"source_ref": sourceReferenceSchema(), "status": schemaString(), "details": schemaObject(), "error": schemaString(), "truncated": schemaBool(),
			}}),
		}, "required": []string{"status"}},
		Annotations: &ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: true},
	}
}

func readDetailRefs(raw any) ([]models.SourceRef, error) {
	if raw == nil {
		return nil, nil
	}
	encoded, err := json.Marshal(raw)
	var refs []models.SourceRef
	if err != nil || json.Unmarshal(encoded, &refs) != nil {
		return nil, fmt.Errorf("source_refs must be an array of original references with string IDs")
	}
	// A merged record may include a seller that supplied no booking URL
	// or ID. Such an offer cannot be followed but must not block valid IDs.
	refs = models.MergeSourceRefs(refs)
	for i := range refs {
		ref := &refs[i]
		ref.Source = strings.ToLower(strings.TrimSpace(ref.Source))
		if ref.Source == "booking.com" {
			ref.Source = "booking"
		}
		if ref.Source == "" || strings.TrimSpace(ref.ID) == "" && strings.TrimSpace(ref.URL) == "" {
			return nil, fmt.Errorf("each source reference requires source and an original id or url")
		}
	}
	return refs, nil
}

func detailStay(params map[string]any, targets []models.SourceRef) error {
	in, out := argString(params, "check_in"), argString(params, "check_out")
	_, hasIn := params["check_in"]
	_, hasOut := params["check_out"]
	openBNB := len(targets) == 1 && targets[0].Source == "openbnb"
	if openBNB && !hasIn && !hasOut && targets[0].URL != "" {
		// The connector reads dates from the URL. Validate them without
		// synthesizing arguments that would override the URL's guest counts.
		u, err := url.Parse(targets[0].URL)
		if err != nil {
			return fmt.Errorf("invalid Airbnb listing URL")
		}
		q := u.Query()
		in, out = q.Get("check_in"), q.Get("check_out")
		hasIn, hasOut = q.Has("check_in"), q.Has("check_out")
	}
	if hasIn != hasOut {
		return fmt.Errorf("provide both check_in and check_out together")
	}
	if !openBNB || hasIn {
		if err := models.ValidateDateRange(in, out); err != nil {
			return err
		}
		if in == out {
			return fmt.Errorf("check_out must follow check_in")
		}
	}
	for _, key := range []string{"rooms", "adults", "infants", "pets"} {
		if value, ok := params[key]; ok {
			b, _ := json.Marshal(value)
			var n int
			if value == nil || json.Unmarshal(b, &n) != nil || n < 0 || int64(n) > 1<<53-1 {
				return fmt.Errorf("%s must be a nonnegative whole number", key)
			}
			if (key == "rooms" || key == "adults") && n == 0 {
				return fmt.Errorf("%s must be a positive integer", key)
			}
			params[key] = n
		}
	}
	if value, ok := params["children_ages"]; ok {
		b, _ := json.Marshal(value)
		var ages []int
		if json.Unmarshal(b, &ages) != nil {
			return fmt.Errorf("children_ages must be an array of ages")
		}
		for _, age := range ages {
			if age < 0 || age > 17 {
				return fmt.Errorf("child ages must be 0-17")
			}
		}
		params["children_ages"] = ages
	}
	return nil
}

// One detail request per endpoint and physical ID. Some sources supply both
// an ID and a deep link, or several seller quotes for that same ID.
func propertyTarget(ref models.SourceRef) (string, string) {
	group, id := ref.Source, ref.ID
	switch ref.Source {
	case "openbnb":
		if id == "" {
			id = openBNBPropertyID(ref.URL)
		}
	case "pricewin":
		if ref.Namespace == "opentravel" || ref.Namespace == "OpenTravel" {
			return "pricewin.opentravel", id
		}
		group = "pricewin.booking"
		fallthrough
	case "booking":
		u, _ := url.Parse(ref.URL)
		id = strings.TrimSuffix(u.Path, "/")
	case "hotelscombined":
		u, _ := url.Parse(ref.URL)
		id = combinedPropertyPath.FindStringSubmatch(u.Path)[1]
	}
	return group, id
}

func detailTargets(refs []models.SourceRef) ([]models.SourceRef, bool) {
	var targets []models.SourceRef
	seen := make(map[string]int)
	for _, ref := range refs {
		if !hotelDetailSupported(ref) {
			continue
		}
		group, id := propertyTarget(ref)
		if i, ok := seen[group]; ok {
			prev := targets[i]
			_, prior := propertyTarget(prev)
			if id != prior {
				return nil, true
			}
			if prev.URL == "" && ref.URL != "" || prev.ID == "" && ref.ID != "" || ref.Namespace == "hotelscombined_hotel" {
				targets[i] = ref
			}
			continue
		}
		seen[group] = len(targets)
		targets = append(targets, ref)
	}
	return targets, false
}

func (s *Server) handleGetDetails(ctx context.Context, args map[string]any, _ ElicitFunc, _ SamplingFunc, _ ProgressFunc) ([]ContentBlock, any, error) {
	ctx = sources.WithUSDQuotes(ctx)
	params := map[string]any{}
	body := map[string]any{}
	id := strings.TrimSpace(argString(args, "detail_id"))
	raw := args["source_refs"]
	if v, ok := args["source_ref"]; ok {
		if raw != nil {
			return nil, nil, fmt.Errorf("pass source_ref or source_refs, not both")
		}
		raw = []any{v}
	}
	if id != "" {
		if raw != nil || args["detail_params"] != nil {
			return nil, nil, fmt.Errorf("use detail_id alone with optional sources, or supply the original references and trip parameters without detail_id")
		}
		for _, k := range []string{"category", "check_in", "check_out", "adults", "rooms", "children_ages", "infants", "pets"} {
			if _, ok := args[k]; ok {
				return nil, nil, fmt.Errorf("the selected detail_id fixes the trip parameters. Use source_refs for a different trip")
			}
		}
		entry, ok := s.loadDetail(id)
		if !ok {
			return detailReply(body, "expired", "The detail ID expired or is unavailable. Retry without detail_id using the original row's source_refs and the response's detail_params.", nil)
		}
		params, _ = entry["detail_params"].(map[string]any)
		if params == nil {
			return detailReply(body, "expired", "Missing trip parameters. Use source_refs with detail_params.", nil)
		}
		raw = entry["source_refs"]
		if snap, ok := entry["search_snapshot"].(map[string]any); ok {
			body["search_snapshot"] = snap
			if raw == nil {
				raw = snap["source_refs"]
			}
		}
		if at := argString(entry, "captured_at"); at != "" {
			body["captured_at"] = at
		}
	} else {
		if v, ok := args["detail_params"]; ok {
			nested, ok := v.(map[string]any)
			if !ok {
				return nil, nil, fmt.Errorf("detail_params must be an object from search")
			}
			maps.Copy(params, nested)
		}
		for _, key := range []string{"category", "check_in", "check_out", "adults", "rooms", "children_ages", "infants", "pets"} {
			if v, ok := args[key]; ok {
				params[key] = v
			}
		}
	}
	category := sources.Category(firstNonEmpty(argString(params, "category"), "hotels"))
	switch category {
	case sources.Hotels, sources.Flights, sources.Ground, sources.Cars:
	default:
		return nil, nil, fmt.Errorf("category must be hotels, flights, ground or cars")
	}
	refs, err := readDetailRefs(raw)
	if err != nil {
		return nil, nil, err
	}
	if len(refs) == 0 && id == "" {
		return nil, nil, fmt.Errorf("pass detail_id or a source_ref or source_refs from one search result")
	}
	selected := make([]models.SourceRef, 0, len(refs))
	for _, r := range refs {
		if sources.Selected(ctx, r.Source) {
			selected = append(selected, r)
		}
	}
	if len(selected) == 0 && len(sources.From(ctx)) > 0 {
		return nil, nil, fmt.Errorf("no source reference on the result matches sources")
	}
	body["source_refs"] = selected
	body["detail_params"] = params
	if category != sources.Hotels {
		return detailReply(body, "unsupported", "This transport source has no verified single-result lookup. Any search_snapshot is the original result. No fare was rechecked.", nil)
	}
	targets, conflict := detailTargets(selected)
	if conflict {
		return detailReply(body, "ambiguous", "Several properties match an endpoint. Pass the intended source_ref and detail_params separately.", nil)
	}
	missing := map[string]bool{}
	for _, ref := range selected {
		missing[ref.Source] = true
	}
	for _, ref := range targets {
		delete(missing, ref.Source)
	}
	if len(missing) > 0 {
		body["unsupported_sources"] = slices.Sorted(maps.Keys(missing))
	}
	if len(targets) == 0 {
		return detailReply(body, "unsupported", "No reference supports a direct property lookup. The original search result is not a new quote.", nil)
	}
	if err := detailStay(params, targets); err != nil {
		return nil, nil, err
	}
	rows := make([]map[string]any, len(targets))
	var wg sync.WaitGroup
	for i, ref := range targets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := map[string]any{"source_ref": ref, "status": "error"}
			rows[i] = r
			defer func() {
				if recover() != nil {
					r["error"] = "provider detail could not be processed"
				}
			}()
			details, err := fetchHotelDetails(ctx, ref, params)
			if err != nil {
				if errors.Is(err, travelmcp.ErrUnsupported) {
					r["status"] = "unsupported"
				}
				r["error"] = err.Error()
				return
			}
			enrichDetailReviews(ctx, ref, details)
			r["details"] = details
			r["status"] = "ok"
		}()
	}
	wg.Wait()
	ok, failed := 0, 0
	for _, r := range rows {
		switch r["status"] {
		case "ok":
			ok++
		case "error":
			failed++
		}
	}
	status := "ok"
	switch {
	case ok == 0 && failed == 0:
		status = "unsupported"
	case ok == 0:
		status = "error"
	case ok != len(rows) || len(missing) > 0:
		status = "partial"
	}
	return detailReply(body, status, fmt.Sprintf("Received property details from %d of %d supported references. Any search_snapshot is the original search result.", ok, len(rows)), rows)
}
