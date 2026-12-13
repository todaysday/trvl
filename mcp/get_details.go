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
	"time"

	"github.com/MikkoParkkola/trvl/internal/detailcache"
	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
	"github.com/MikkoParkkola/trvl/internal/travelmcp"
)

func getDetailsTool() ToolDef {
	return ToolDef{
		Name: "get_details", Title: "Inspect a search result",
		Description: "Inspect one result using detail_id or its source_refs and detail_params. For 1-10 results pass detail_ids, or items with one lookup per object. Batch items retain input order and independent statuses. An item marked truncated can be requested individually. Set compare_providers to look up the same property across booking channels. Prefer the selected row's detail_params over the search response's, especially for full-month alternatives or partial stays. For OpenBNB use source_ref with source=openbnb and its numeric id or full Airbnb /rooms/ URL. Dates and guests in the Airbnb URL apply unless overridden. For PriceWin hotel redirects, use detail_id to recheck starting prices from the original sellers. For PriceWin direct hotels use source=pricewin, namespace=opentravel and id=propertyId. Omit both dates for static OpenBNB, OpenTravel or rental information. Dated rental lookups retrieve source calendars, quotes, estimates or published lease terms where available; inspect availability, occupancy and quote verification flags. HousingAnywhere and Wunderflats estimates keep known charges, unknown costs and deposits separate. Uniplaces can verify public dated payment schedules after reconciliation. Original numeric Agoda property IDs provide static information, photos and review scores, without availability or dated prices. Use rate_plan_id for one OpenTravel plan's cancellation terms or compare_url to compare a hotel link via PriceWin. After 10 minutes of inactivity or eviction, retry an expired ID with the original references and trip parameters. By default request available details including offers, policies, photos and review samples. Restrict sources to inspect a particular channel. search_snapshot records the original result only. Transitous and Swiss Transport references refresh the original trip's schedules and stops without fares or seat inventory; Swiss occupancy is a forecast. RegioJet original route-and-station references refresh one REGULAR adult's class fares, seat availability and terms, with surcharges separate. Preserve source_refs URLs for the service date, segment and currency. 12Go can recheck the same departure and fare using complete original trip references. For a saved PriceWin one-way fare set force_refresh=true to check the original itinerary and sellers. Other transport sources without a verified detail endpoint return unsupported and never repeat a broad search.",
		InputSchema: InputSchema{Type: "object", Properties: map[string]Property{
			"detail_ids":          {Type: "array", Items: &Property{Type: "string"}, Description: "1-10 detail IDs. Share optional sources and price freshness controls. Each item keeps its own dates and party."},
			"items":               {Type: "array", Items: &Property{Type: "object"}, Description: "1-10 individual get_details argument objects. Pass one detail_id or one property's references with that row's own trip parameters in each. No nested batches."},
			"detail_id":           {Type: "string", Description: "Opaque short-lived ID from one search result. Can be combined with sources, price freshness controls or rate_plan_id."},
			"force_refresh":       {Type: "boolean", Description: "Bypass local price caches. With a PriceWin one-way flight detail_id, true also requests a single-page route search for the original itinerary, sellers and party. PriceWin can return cached offers."},
			"pricewin_seller":     {Type: "string", Description: "With detail_id, recheck only this original PriceWin seller (case-insensitive). Use the seller from a hotel redirect or a one-way flight offer. Flights also require force_refresh=true."},
			"max_price_age":       {Type: "integer", Description: "Maximum age in seconds of cached HotelsCombined search offers from the original observation (default 600, 0 always refreshes). Reading the card does not reset price age."},
			"stale_if_error":      {Type: "boolean", Description: "Allow a clearly marked stale HotelsCombined search price if the lookup fails and its cache entry is still available. Never implies current availability."},
			"rate_plan_id":        {Type: "string", Description: "Read only the cancellation terms of this OpenTravel roomTypes[].ratePlanId from dated details. Supply the same OpenTravel property reference and check_in or its detail_id."},
			"compare_providers":   {Type: "boolean", Description: "Dated hotels only. Reuse the original card or supply comparison_property with original references. Search selected channels for the same property and compare matching room terms separately from discovery rates."},
			"comparison_property": {Type: "object", Description: "For stateless comparison copy name, location (city), address, lat, lon and property_type from the original listing when available. A name alone cannot prove identity."},
			"compare_url":         {Type: "string", Description: "Compare a single HTTPS hotel link from Booking.com, Agoda, Traveloka, Trip.com, Hotels.com or Airbnb via PriceWin. Supply check_in and check_out, optionally adults and children_ages. Link dates and guests take priority. Use instead of a detail_id or references. Keep the returned currency."},
			"source_refs":         {Type: "array", Items: &Property{Type: "object"}, Description: "Copy all source_refs from a single result, preserving source, id, url, namespace and kind."},
			"source_ref":          {Type: "object", Description: "One original property reference instead of source_refs. For monthly rentals and Flatio, use the original listing URL and the selected row's trip parameters. Dated quotes, calendar checks and party checks depend on source support; read the returned verification flags. For Agoda static details, use source=agoda and the original numeric property id."},
			"sources":             {Type: "array", Items: &Property{Type: "string"}, Description: "Optional channel IDs from providers_list. Never seller names."},
			"detail_params":       {Type: "object", Description: "Copy the selected row's detail_params when present, otherwise the search response's. This preserves the actual dates of full-month alternatives and partial stays when using original references."},
			"category":            {Type: "string", Description: "hotels (default), flights, ground or cars. May also come from detail_params."},
			"check_in":            {Type: "string", Description: "Hotel check-in YYYY-MM-DD."},
			"check_out":           {Type: "string", Description: "Hotel check-out YYYY-MM-DD."},
			"requested_check_out": {Type: "string", Description: "Original end of stay for a monthly alternative, copied from detail_params."},
			"rental_check_out":    {Type: "string", Description: "Paid lease end for a monthly alternative. Must equal check_out."},
			"adults":              {Type: "integer", Description: "Number of adults. OpenBNB uses the listing URL or its own default when omitted."},
			"infants":             {Type: "integer", Description: "Nonnegative infant count, separate from children_ages, for OpenBNB and rental details. Source coverage varies; check returned occupancy and pricing verification flags."},
			"pets":                {Type: "integer", Description: "Nonnegative pet count for OpenBNB and rental details. Acceptance and additional charges depend on the source; a supplied count alone does not verify either."},
			"rooms":               {Type: "integer", Description: "Number of rooms, default 1."},
			"children_ages":       {Type: "array", Items: &Property{Type: "integer"}, Description: "Child ages, one per child."},
		}},
		OutputSchema: map[string]any{"type": "object", "properties": map[string]any{
			"items": schemaArray(schemaObject()), "count": schemaInt(), "ok_count": schemaInt(), "unique_count": schemaInt(),
			"status":  schemaStringDesc("ok, partial, error, unsupported, ambiguous or expired"),
			"message": schemaString(), "detail_params": schemaObject(), "source_refs": schemaArray(sourceReferenceSchema()),
			"search_snapshot": schemaObject(), "captured_at": schemaStringDesc("Original search time, not a quote refresh."),
			"cache_age_seconds":         schemaIntDesc("Age of the original search card. HotelsCombined search offers carry their own cache_age_seconds and price_verified_at inside details."),
			"truncated":                 schemaBool(),
			"detail_references_omitted": schemaInt(),
			"unsupported_sources":       schemaStringArrayDesc("Channels without a direct lookup for this card."),
			"provider_comparison":       schemaObject(),
			"verification_summary":      schemaObject(),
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
	// Reject an obsolete selector before merging, narrowing or comparing.
	// A stale card must never trigger a new search through a different source.
	for _, ref := range refs {
		if sources.Retired(ref.Source) {
			return nil, fmt.Errorf("unknown source %q. Repeat the search with google_hotels", ref.Source)
		}
		if strings.EqualFold(strings.TrimSpace(ref.Source), "google_hotels") && sources.Retired(ref.Namespace) {
			return nil, fmt.Errorf("unknown Google Hotels namespace %q. Use an original google_hotels reference", ref.Namespace)
		}
	}
	// A merged record may include a seller that supplied no booking URL
	// or ID. Such an offer cannot be followed but must not block valid IDs.
	refs = models.MergeSourceRefs(refs)
	for i := range refs {
		ref := &refs[i]
		ref.Source = strings.ToLower(strings.TrimSpace(ref.Source))
		normalizeGoogleRef(ref)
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
	openTravel := len(targets) == 1 && priceWinOpenTravel(targets[0])
	staticAgoda := len(targets) == 1 && hotels.AgodaDetailSupported(targets[0])
	rentals := len(targets) > 0
	for _, ref := range targets {
		rentals = rentals && hotels.RentalListingKey(ref) != ""
	}
	policy := openTravel && argString(params, "rate_plan_id") != ""
	if policy && !hasOut {
		if err := models.ValidateDate(in); err != nil {
			return err
		}
	} else if hasIn != hasOut {
		return fmt.Errorf("provide both check_in and check_out together")
	} else if !openBNB && !openTravel && !rentals && !staticAgoda || hasIn {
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
		agesRaw, _ := value.([]any)
		if value == nil || slices.Contains(agesRaw, nil) {
			return fmt.Errorf("children_ages must be an array of ages")
		}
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
	if key := hotels.RentalListingKey(ref); key != "" {
		return group, key
	}
	switch ref.Source {
	case "openbnb":
		if id == "" {
			id = openBNBPropertyID(ref.URL)
		}
	case "pricewin":
		if priceWinOpenTravel(ref) {
			return "pricewin.opentravel", id
		}
		if ref.Namespace == "compare_link" {
			return "pricewin.compare_link", ref.URL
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
	// Native results may emit the listing URL and its ID as separate
	// references. Pair them only within one unambiguous rental provider.
	// A Google result may include both an opaque detail key and a place
	// ID. Check for ambiguity within each namespace and use one endpoint.
	var entity, place string
	for _, ref := range refs {
		if ref.Source != "google_hotels" || !hotelDetailSupported(ref) {
			continue
		}
		dest := &place
		if ref.Namespace == googleEntityNS {
			dest = &entity
		}
		if *dest != "" && *dest != ref.ID {
			return nil, true
		}
		*dest = ref.ID
	}
	rentalIDs := map[string]string{}
	for _, ref := range refs {
		if ref.ID == "" || (!hotels.MonthlyOnlyProvider(ref.Source) && ref.Source != "flatio") ||
			ref.Namespace != "" && ref.Namespace != ref.Source || ref.Kind != "" && ref.Kind != "property" && ref.Kind != "listing" && ref.Kind != "hotel" {
			continue
		}
		if prior := rentalIDs[ref.Source]; prior != "" && prior != ref.ID {
			return nil, true
		}
		rentalIDs[ref.Source] = ref.ID
	}
	for _, ref := range refs {
		if ref.Source == "google_hotels" && entity != "" && ref.Namespace != googleEntityNS {
			continue
		}
		if !hotelDetailSupported(ref) {
			continue
		}
		if id := rentalIDs[ref.Source]; id != "" && ref.ID == "" {
			ref.ID = id
			if hotels.RentalListingKey(ref) == "" {
				return nil, true
			}
		}
		group, id := propertyTarget(ref)
		if i, ok := seen[group]; ok {
			prev := targets[i]
			_, prior := propertyTarget(prev)
			if id != prior {
				return nil, true
			}
			// Prefer the selected HC link (including its filters) over a
			// subsequent unfiltered comparison link to the same property.
			if prev.URL == "" && ref.URL != "" || prev.ID == "" && ref.ID != "" || ref.Namespace == "hotelscombined_hotel" && prev.Namespace != "hotelscombined_hotel" {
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
	if _, ids := args["detail_ids"]; ids {
		return s.batchDetails(ctx, args)
	}
	if _, items := args["items"]; items {
		return s.batchDetails(ctx, args)
	}
	return s.oneDetail(ctx, args)
}

func (s *Server) oneDetail(ctx context.Context, args map[string]any) ([]ContentBlock, any, error) {
	ctx = sources.WithUSDQuotes(ctx)
	ctx, err := detailcache.WithPricePolicy(ctx, args)
	if err != nil {
		return nil, nil, err
	}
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
	_, compare := args["compare_url"]
	_, policy := args["rate_plan_id"]
	compareChannels, validFlag := args["compare_providers"].(bool)
	if _, exists := args["compare_providers"]; exists && !validFlag {
		return nil, nil, fmt.Errorf("compare_providers must be a boolean")
	}
	if _, exists := args["comparison_property"]; exists && (!compareChannels || id != "") {
		return nil, nil, fmt.Errorf("comparison_property requires compare_providers with original references instead of detail_id")
	}
	if compareChannels && (compare || policy) {
		return nil, nil, fmt.Errorf("compare_providers cannot be combined with compare_url or rate_plan_id")
	}
	if compare {
		if raw != nil || id != "" || policy {
			return nil, nil, fmt.Errorf("use compare_url with trip parameters only")
		}
		link := strings.TrimSpace(argString(args, "compare_url"))
		if !travelmcp.PriceWinComparisonURL(link) {
			return nil, nil, fmt.Errorf("compare_url must be an HTTPS hotel link from Booking.com, Agoda, Traveloka, Trip.com, Hotels.com or Airbnb")
		}
		raw = []models.SourceRef{{Source: "pricewin", Namespace: "compare_link", URL: link}}
	}
	if id != "" {
		if raw != nil || args["detail_params"] != nil {
			return nil, nil, fmt.Errorf("use detail_id alone with optional sources, or supply the original references and trip parameters without detail_id")
		}
		for _, k := range []string{"category", "check_in", "check_out", "requested_check_out", "rental_check_out", "adults", "rooms", "children_ages", "infants", "pets"} {
			if _, ok := args[k]; ok {
				return nil, nil, fmt.Errorf("the selected detail_id fixes the trip parameters. Use source_refs for a different trip")
			}
		}
		entry, ok := s.loadDetail(id)
		if !ok {
			return detailReply(body, "expired", "The detail ID expired or is unavailable. Retry without detail_id using the original row's source_refs and its detail_params when present; otherwise use the search response's detail_params.", nil)
		}
		params, _ = entry["detail_params"].(map[string]any)
		if params == nil {
			return detailReply(body, "expired", "Missing trip parameters. Retry without detail_id using the original row's source_refs and its detail_params when present; otherwise use the search response's detail_params.", nil)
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
			if captured, err := time.Parse(time.RFC3339Nano, at); err == nil {
				body["cache_age_seconds"] = max(0, int64(time.Since(captured)/time.Second))
			}
		}
	} else {
		if v, ok := args["detail_params"]; ok {
			nested, ok := v.(map[string]any)
			if !ok {
				return nil, nil, fmt.Errorf("detail_params must be an object from search")
			}
			maps.Copy(params, nested)
			// A caller-supplied new trip must not inherit the previous
			// lease comparison or its shorter effective-price period.
			for _, date := range []string{"check_in", "check_out"} {
				if _, ok := args[date]; ok && argString(args, date) != argString(params, date) {
					delete(params, "requested_check_out")
					delete(params, "rental_check_out")
					break
				}
			}
		}
		for _, key := range []string{"category", "check_in", "check_out", "requested_check_out", "rental_check_out", "adults", "rooms", "children_ages", "infants", "pets"} {
			if v, ok := args[key]; ok {
				params[key] = v
			}
		}
	}
	category := sources.Category(firstNonEmpty(argString(params, "category"), "hotels"))
	if (compare || policy || compareChannels) && category != sources.Hotels {
		return nil, nil, fmt.Errorf("compare_url, compare_providers and rate_plan_id apply to hotels only")
	}
	for _, key := range []string{"rate_plan_id", "force_refresh", "max_price_age", "stale_if_error", "pricewin_seller"} {
		if _, ok := params[key]; ok {
			return nil, nil, fmt.Errorf("pass %s as a top-level argument", key)
		}
	}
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
		return nil, nil, fmt.Errorf("pass detail_id, source_ref or source_refs from one search result, or compare_url")
	}
	selected := make([]models.SourceRef, 0, len(refs))
	for _, r := range refs {
		if r.Source == "pricewin" && r.Namespace == "compare_link" && !compare {
			return nil, nil, fmt.Errorf("pass the link explicitly as compare_url to compare prices")
		}
		if policy && !priceWinOpenTravel(r) {
			continue
		}
		if sources.Selected(ctx, r.Source) {
			selected = append(selected, r)
		}
	}
	seller := strings.TrimSpace(argString(args, "pricewin_seller"))
	if _, supplied := args["pricewin_seller"]; supplied {
		if id == "" || seller == "" || compare || compareChannels || policy || category != sources.Hotels && category != sources.Flights {
			return nil, nil, fmt.Errorf("pricewin_seller requires a seller name and a hotel or one-way flight detail_id without comparison or policy options")
		}
		if category == sources.Flights && args["force_refresh"] != true {
			return nil, nil, fmt.Errorf("pricewin_seller for flights requires force_refresh=true")
		}
		selected, err = priceWinSellerRefs(category, selected, seller)
		if err != nil {
			return nil, nil, err
		}
	}
	if policy {
		rate := strings.TrimSpace(argString(args, "rate_plan_id"))
		if rate == "" || len(selected) == 0 {
			return nil, nil, fmt.Errorf("rate_plan_id requires a nonempty ratePlanId and the corresponding PriceWin OpenTravel property")
		}
		params["rate_plan_id"] = rate
	}
	var comparison *providerComparison
	if compareChannels {
		if _, conflict := detailTargets(refs); conflict {
			return detailReply(body, "ambiguous", "Select a single property before comparing providers.", nil)
		}
		// Reuse the direct validator before starting any comparison I/O.
		if err := detailStay(params, nil); err != nil {
			return nil, nil, err
		}
		comparison, err = compareProperty(ctx, args, body, params, refs)
		if err != nil {
			return nil, nil, err
		}
		body["provider_comparison"] = comparison
		selected = models.MergeSourceRefs(selected, comparison.SourceRefs)
	}
	if len(selected) == 0 && len(sources.From(ctx)) > 0 && comparison == nil {
		return nil, nil, fmt.Errorf("no source reference on the result matches sources")
	}
	body["source_refs"] = selected
	body["detail_params"] = params
	if policy {
		trip := maps.Clone(params)
		delete(trip, "rate_plan_id")
		body["detail_params"] = trip
	}
	if category == sources.Flights && args["force_refresh"] == true && slices.ContainsFunc(selected, func(r models.SourceRef) bool { return r.Source == "pricewin" }) {
		return priceWinFlightDetails(ctx, selected, body, seller)
	}
	if category != sources.Hotels {
		return transportDetails(ctx, category, selected, body)
	}
	targets, conflict := detailTargets(selected)
	if conflict {
		return detailReply(body, "ambiguous", "Several properties match an endpoint. Pass the intended source_ref and detail_params separately.", nil)
	}
	var priceWinHotel *models.HotelResult
	if !compareChannels && !policy && !compare {
		priceWinHotel = priceWinHotelSnapshot(body, selected)
		if priceWinHotel != nil {
			// A single property query covers all original PriceWin sellers.
			targets = slices.DeleteFunc(targets, func(r models.SourceRef) bool {
				return r.Source == "pricewin" && travelmcp.PriceWinSellerLink(r.URL)
			})
			targets = append(targets, priceWinHotel.SourceRefs[0])
		}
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
	if len(targets) == 0 && comparison != nil {
		comparison.groupRates(params)
		return detailReply(body, "partial", "See provider_comparison for discovery results. No matched source supports a direct refresh.", nil)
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
			var details map[string]any
			var err error
			if priceWinHotel != nil && ref == priceWinHotel.SourceRefs[0] {
				details, err = priceWinHotelDetails(ctx, priceWinHotel, body, params)
			} else {
				details, err = fetchHotelDetails(ctx, ref, params)
			}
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
			if ref.Source == "pricewin" && details["recheck_status"] != nil && details["recheck_status"] != "matched" {
				r["status"] = "partial"
			}
			if ref.Source == "hotelscombined" && details["search_offers_status"] == "stale_if_error" {
				r["status"] = "stale"
			}
		}()
	}
	wg.Wait()
	ok, failed, stale, partial := 0, 0, 0, 0
	for _, r := range rows {
		switch r["status"] {
		case "ok":
			ok++
		case "error":
			failed++
		case "stale":
			stale++
		case "partial":
			partial++
		}
	}
	status := "ok"
	switch {
	case stale > 0 || partial > 0:
		status = "partial"
	case ok == 0 && failed == 0:
		status = "unsupported"
	case ok == 0:
		status = "error"
	case ok != len(rows) || len(missing) > 0:
		status = "partial"
	}
	if comparison != nil {
		comparison.addDirectRates(ctx, rows, params)
		if comparison.Status != "matched" && status == "ok" || comparison.Status == "matched" && status != "ok" {
			status = "partial"
		}
	}
	message := fmt.Sprintf("Received property details from %d of %d supported references. Any search_snapshot is the original search result.", ok, len(rows))
	if partial > 0 {
		message += " PriceWin could not confirm every seller with a fresh quote. Check recheck_status and provider_cached."
	}
	if stale > 0 {
		message += " HotelsCombined refresh failed. Its cached search offers are stale and do not confirm current prices."
	}
	return detailReply(body, status, message, rows)
}
