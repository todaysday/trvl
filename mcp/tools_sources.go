package mcp

import (
	"context"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/ground"
	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
	"github.com/MikkoParkkola/trvl/internal/travelmcp"
)

// Source selection belongs to the logical request. Composed searches inherit it
// through context even when their individual option structs omit Sources.
func sourceArgs(args map[string]any, category sources.Category) ([]string, error) {
	raw, exists := args["sources"]
	if !exists {
		return nil, nil
	}
	var names []string
	switch value := raw.(type) {
	case []string:
		names = append([]string{}, value...)
	case []any:
		names = make([]string, 0, len(value))
		for _, item := range value {
			name, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("sources must be an array of source IDs")
			}
			names = append(names, name)
		}
	default:
		return nil, fmt.Errorf("sources must be an array of source IDs")
	}
	normalized, err := sources.Normalize(names, category)
	if err != nil {
		return nil, err
	}
	// Keep an explicit all distinguishable from absence until Bind processes it.
	if normalized == nil {
		return []string{}, nil
	}
	return normalized, nil
}

func withRequestSources(ctx context.Context, args map[string]any) (context.Context, error) {
	// Some tools only consume these fields for a detail or reverify call.
	// A removed selector must not silently turn into unrestricted discovery.
	ref, _ := args["source_ref"].(map[string]any)
	for _, obj := range []map[string]any{args, ref} {
		if name := argString(obj, "source"); sources.Retired(name) {
			return ctx, fmt.Errorf("unknown source %q. Repeat the search with google_hotels", name)
		}
	}
	selected, err := sourceArgs(args, "")
	if err != nil {
		return ctx, err
	}
	if selected != nil {
		if len(sources.From(ctx)) > 0 {
			for _, id := range selected {
				if !sources.Selected(ctx, id) {
					return ctx, fmt.Errorf("source %s is outside the inherited sources", id)
				}
			}
			if len(selected) == 0 {
				return ground.WithLocationCache(ctx), nil
			}
		}
		ctx, err = sources.With(ctx, selected)
		if err != nil {
			return ctx, err
		}
	}
	return ground.WithLocationCache(ctx), nil
}

// Disambiguate Google's two products before installing a cross-domain scope.
func domainSourceArgs(target string, args map[string]any) (map[string]any, error) {
	if _, ok := args["sources"]; !ok {
		return args, nil
	}
	var category sources.Category
	switch target {
	case "search_flights", "plan_flight_bundle", "search_dates", "get_flight_price_insight", "find_interactive",
		"suggest_dates", "optimize_multi_city", "optimize_nested_rt", "optimize_trip_dates", "optimize_booking", "search_hidden_city":
		category = sources.Flights
	case "search_cars":
		category = sources.Cars
	case "list_filters", "list_sources", "providers_list", "list_amenities":
		category = sources.Category(strings.ToLower(strings.TrimSpace(argString(args, "category"))))
		if category == "" && target == "list_amenities" {
			category = sources.Hotels
		}
	default:
		return args, nil
	}
	ids, err := sourceArgs(args, category)
	if err != nil {
		return nil, err
	}
	args = maps.Clone(args)
	args["sources"] = ids
	return args, nil
}

// The smart router already dispatches to wrapped handlers. Only carry the
// request scope here, without taking its semaphore for a second time.
func (s *Server) sourceScopeHandler(inner ToolHandler) ToolHandler {
	return func(ctx context.Context, args map[string]any, elicit ElicitFunc, sampling SamplingFunc, progress ProgressFunc) ([]ContentBlock, interface{}, error) {
		if _, ok := args["sources"]; ok {
			target, _ := s.resolveTravelTarget(argString(args, "intent"), argString(args, "action"), argString(args, "query"))
			scoped := smartToolParams(args)
			scoped["sources"] = args["sources"]
			normalized, err := domainSourceArgs(target, scoped)
			if err != nil {
				return nil, nil, err
			}
			args = maps.Clone(args)
			args["sources"] = normalized["sources"]
		}
		ctx, err := withRequestSources(ctx, args)
		if err != nil {
			return nil, nil, err
		}
		args = maps.Clone(args)
		delete(args, "sources") // top-level router scope is inherited, not a domain option
		return inner(ctx, args, elicit, sampling, progress)
	}
}

// A currency specified by an MCP client or a local display preference must
// not change the quote we request. Never reinterpret a supplier's response,
// a stored booking, an exchange-rate input, or an existing watch as USD.
func requestsProviderPrices(name string) bool {
	switch name {
	case "search_hotels", "search_hotels_with_details", "search_accommodations", "search_hotel_by_name",
		"hotel_prices", "hotel_rooms", "search_flights", "plan_flight_bundle", "search_dates",
		"search_ground", "search_cars", "search_airport_transfers", "search_route", "plan_multimodal",
		"plan_journey", "plan_trip", "calculate_trip_cost", "optimize_trip_dates", "optimize_booking",
		"detect_travel_hacks", "detect_accommodation_hacks", "search_hidden_city", "optimize_nested_rt",
		"assess_trip", "coalesce_trip", "find_interactive", "search_natural", "plan_natural",
		"suggest_dates", "optimize_multi_city", "find_trip_window", "weekend_getaway":
		return true
	}
	return false
}

func searchRequestArgs(name string, args map[string]any) map[string]any {
	if !requestsProviderPrices(name) {
		return args
	}
	out := make(map[string]any, len(args)+1)
	maps.Copy(out, args)
	out["currency"] = sources.RequestUSD
	if stayBudgetTool(name) {
		if code := strings.ToUpper(strings.TrimSpace(argString(args, "currency"))); code != "" {
			out["currency"] = code
		}
	}
	return out
}

func withSourcesSchema(tool ToolDef) ToolDef {
	if requestsProviderPrices(tool.Name) && !stayBudgetTool(tool.Name) {
		tool.InputSchema.Properties = maps.Clone(tool.InputSchema.Properties)
		delete(tool.InputSchema.Properties, "currency")
	}
	supported := []string{
		"travel", "plan_natural", "plan_journey", "search_flights", "plan_flight_bundle", "find_interactive", "search_dates", "get_flight_price_insight",
		"search_accommodations", "search_hotels", "search_hotels_with_details", "search_hotel_by_name", "hotel_prices", "hotel_reviews", "hotel_rooms",
		"search_ground", "search_cars", "calculate_trip_cost", "weekend_getaway", "suggest_dates", "optimize_multi_city", "plan_multimodal", "plan_trip", "search_route",
		"detect_travel_hacks", "detect_accommodation_hacks", "search_natural", "find_trip_window", "optimize_trip_dates", "assess_trip", "optimize_booking",
		"search_hidden_city", "optimize_nested_rt", "arbitrage_report", "coalesce_trip",
	}
	if !slices.Contains(supported, tool.Name) {
		return tool
	}
	tool.InputSchema.Properties = maps.Clone(tool.InputSchema.Properties)
	tool.InputSchema.Properties["sources"] = Property{Type: "array", Items: &Property{Type: "string"}, Description: "Restrict acquisition sources for this request and composed subsearches. Omit or use [all] for active defaults. New IDs: openbnb, pricewin, hotelscombined, virail, go2trip, 12go; native IDs such as google_hotels, trivago, booking, google_flights, kiwi, db remain available. Unknown IDs are rejected before provider calls. The single google_hotels source includes brand families, amenities and deals. Missing adapters are reported when explicitly selected."}
	if tool.Name == "search_cars" {
		tool.InputSchema.Properties["sources"] = Property{Type: "array", Items: &Property{Type: "string"}, Description: "Limit rental-car searches to source IDs from providers_list(category=cars), e.g. skyscanner. Omit or use [all] for defaults."}
	}
	if tool.Name == "search_flights" || tool.Name == "search_ground" {
		tool.InputSchema.Properties["adults"] = Property{Type: "integer", Description: "Number of adult passengers (default 1)"}
	}
	if tool.Name == "hotel_prices" || tool.Name == "hotel_reviews" || tool.Name == "hotel_rooms" || tool.Name == "search_accommodations" {
		tool.InputSchema.Properties["source_ref"] = Property{Type: "object", Description: "Original source_refs entry from a result: {source,id,url,namespace,kind}. Pass IDs unchanged. Routes details to that acquisition source; namespace distinguishes PriceWin booking and opentravel IDs. Use instead of hotel_id for independent MCP results."}
		tool.InputSchema.Properties["source"] = Property{Type: "string", Description: "Detail source shorthand, used with hotel_id or source_id and optional source_url/namespace. Prefer source_ref from the result."}
		tool.InputSchema.Properties["source_id"] = Property{Type: "string", Description: "Opaque original source identifier; never reinterpret as a Google ID"}
		tool.InputSchema.Properties["source_url"] = Property{Type: "string", Description: "Original property URL from the selected source"}
		tool.InputSchema.Properties["namespace"] = Property{Type: "string", Description: "Original source namespace when present (PriceWin: booking or opentravel)"}
		if tool.Name == "hotel_reviews" {
			tool.InputSchema.Properties["offset"] = Property{Type: "integer", Description: "OpenBNB review pagination offset"}
			for _, key := range []string{"sortingPreference", "query", "tagName"} {
				tool.InputSchema.Properties[key] = Property{Type: "string", Description: "Optional OpenBNB review filter; forwarded with its original upstream name"}
			}
		}
		if tool.Name != "search_accommodations" {
			tool.InputSchema.Required = slices.DeleteFunc(slices.Clone(tool.InputSchema.Required), func(v string) bool { return v == "hotel_id" })
			tool.InputSchema.Properties["adults"] = Property{Type: "integer", Description: "Number of adults for the requested quote (default 2)"}
			tool.InputSchema.Properties["children_ages"] = Property{Type: "array", Items: &Property{Type: "integer"}, Description: "Child ages for this quote"}
			tool.InputSchema.Properties["rooms"] = Property{Type: "integer", Description: "Number of rooms (default 1); unsupported occupancies are rejected"}
			tool.OutputSchema = map[string]any{"oneOf": []any{tool.OutputSchema, map[string]any{
				"type": "object", "properties": map[string]any{"success": schemaBool(), "source_ref": sourceReferenceSchema(), "details": schemaObject()},
				"required": []string{"success", "source_ref", "details"},
			}}}
		}
	}
	addSourceReferenceSchemas(tool.OutputSchema)
	return tool
}

func sourceReferenceSchema() map[string]any {
	return map[string]any{"type": "object", "properties": map[string]any{
		"source": schemaString(), "id": schemaString(), "url": schemaString(), "namespace": schemaString(), "kind": schemaString(),
	}, "required": []string{"source"}}
}

// Add provenance to documented result and quote objects; existing output
// contracts remain valid and keep their required legacy fields.
func addSourceReferenceSchemas(node any) {
	m, ok := node.(map[string]any)
	if !ok {
		return
	}
	if props, ok := m["properties"].(map[string]any); ok {
		_, hasSources := props["sources"]
		_, hasPrice := props["price"]
		_, hasCurrency := props["currency"]
		if hasSources || hasPrice && hasCurrency {
			props["source_refs"] = schemaArray(sourceReferenceSchema())
		}
		if _, hotel := props["hotel_id"]; hotel && hasPrice {
			props["source_details"] = schemaArray(schemaObject())
		}
		for _, value := range props {
			addSourceReferenceSchemas(value)
		}
	}
	if items, exists := m["items"]; exists {
		addSourceReferenceSchemas(items)
	}
	for _, key := range []string{"oneOf", "anyOf", "allOf"} {
		if variants, ok := m[key].([]any); ok {
			for _, item := range variants {
				addSourceReferenceSchemas(item)
			}
		}
	}
}

func hotelSourceRef(args map[string]any) (*models.SourceRef, error) {
	var ref models.SourceRef
	if raw, exists := args["source_ref"]; exists {
		fields, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("source_ref must be an object with source and id or url")
		}
		for key, target := range map[string]*string{"source": &ref.Source, "id": &ref.ID, "url": &ref.URL, "namespace": &ref.Namespace, "kind": &ref.Kind} {
			if value, exists := fields[key]; exists {
				str, ok := value.(string)
				if !ok {
					return nil, fmt.Errorf("source_ref.%s must be a string", key)
				}
				*target = str
			}
		}
	} else if source := argString(args, "source"); source != "" {
		ref = models.SourceRef{Source: source, ID: firstNonEmpty(argString(args, "source_id"), argString(args, "hotel_id")), URL: firstNonEmpty(argString(args, "source_url"), argString(args, "booking_url")), Namespace: argString(args, "namespace")}
	} else {
		return nil, nil
	}
	names, err := sources.Normalize([]string{ref.Source}, sources.Hotels)
	if err != nil || len(names) != 1 {
		if err == nil {
			err = fmt.Errorf("source_ref must select one concrete source")
		}
		return nil, err
	}
	ref.Source = names[0]
	normalizeGoogleRef(&ref)
	if strings.TrimSpace(ref.ID) == "" && strings.TrimSpace(ref.URL) == "" {
		return nil, fmt.Errorf("source_ref must contain an original id or url")
	}
	return &ref, nil
}

func prepareHotelDetail(ctx context.Context, args map[string]any) (context.Context, map[string]any, *models.SourceRef, error) {
	ctx, err := withRequestSources(ctx, args)
	if err != nil {
		return ctx, args, nil, err
	}
	ref, err := hotelSourceRef(args)
	if err != nil || ref == nil {
		return ctx, args, ref, err
	}
	if err := sources.Require(ctx, ref.Source); err != nil {
		return ctx, args, nil, err
	}
	ctx, err = sources.With(ctx, []string{ref.Source})
	if err != nil {
		return ctx, args, nil, err
	}
	if ref.Source == "google_hotels" {
		if !hotelDetailSupported(*ref) {
			return ctx, args, nil, fmt.Errorf("native Google detail requires a valid source_ref.id and matching namespace")
		}
		args = maps.Clone(args)
		args["hotel_id"] = ref.ID
	}
	return ctx, args, ref, nil
}

var sourceHotelDetailsFunc = travelmcp.Details

func sourceHotelDetails(ctx context.Context, args map[string]any, ref models.SourceRef, kind string) ([]ContentBlock, interface{}, error) {
	if kind != "reviews" {
		if err := models.ValidateDateRange(argString(args, "check_in"), argString(args, "check_out")); err != nil {
			return nil, nil, err
		}
	}
	params := maps.Clone(args)
	params["id"], params["url"], params["namespace"] = ref.ID, ref.URL, ref.Namespace
	params["kind"] = ref.Kind
	params["adults"], params["rooms"] = argInt(args, "adults", 2), argInt(args, "rooms", 1)
	if children := argIntSlice(args, "children_ages"); children != nil {
		params["children_ages"] = children
	}
	var details any
	var err error
	if ref.Source == "google_hotels" && ref.Namespace == googleEntityNS {
		if kind == "reviews" {
			return nil, nil, fmt.Errorf("use get_details with stay dates to read the Google entity review sample")
		}
		details, err = fetchHotelDetails(ctx, ref, params)
	} else {
		details, err = sourceHotelDetailsFunc(ctx, ref.Source, kind, params)
	}
	if err != nil {
		return nil, nil, err
	}
	result := map[string]any{"success": true, "source_ref": ref, "details": details}
	content, err := buildAnnotatedContentBlocks("Retrieved "+kind+" from "+ref.Source+" using the original source reference.", result)
	return content, result, err
}

func nativeHotelDetailsSelected(ctx context.Context) bool {
	return sources.Selected(ctx, "google_hotels") || sources.Selected(ctx, "booking") || sources.Selected(ctx, "agoda")
}

// Legacy native results may carry the property link only at the top level.
// Keep that compatible while refusing city/search links for room drill-down.
func nativeRoomBookingURL(h models.HotelResult) string {
	if sourceURL := hotels.BookingSourceURL(h); sourceURL != "" {
		return sourceURL
	}
	if hotels.IsBookingRoomsURL(h.BookingURL) {
		if parsed, err := url.Parse(h.BookingURL); err == nil && strings.HasPrefix(parsed.Path, "/hotel/") {
			return h.BookingURL
		}
	}
	return ""
}

func reverifySourceHotel(ctx context.Context, hotel models.HotelResult, req hotelSearchRequest, need models.AccommodationNeed, checkedAt time.Time) (models.HotelResult, *hotels.RoomAvailability, error) {
	source := hotel.SourceRefs[0].Source
	opts := req.Options
	enriched, err := travelmcp.EnrichHotel(ctx, source, hotel, travelmcp.HotelRequest{
		Location: req.Location, CheckIn: req.CheckIn, CheckOut: req.CheckOut,
		Adults: adultsFromGuests(opts.Guests, opts.ChildrenAges), ChildrenAges: opts.ChildrenAges,
		Rooms: opts.Rooms, Currency: opts.Currency,
	})
	if err != nil {
		return hotel, nil, err
	}
	return enriched, &hotels.RoomAvailability{Success: true, HotelID: enriched.HotelID, Name: enriched.Name,
		Rooms: roomTypesFromHotelSearchInventory(enriched, need, checkedAt)}, nil
}
