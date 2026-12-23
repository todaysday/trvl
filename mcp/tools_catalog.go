package mcp

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/cars"
	"github.com/MikkoParkkola/trvl/internal/ground"
	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/providers"
	"github.com/MikkoParkkola/trvl/internal/sources"
	"github.com/MikkoParkkola/trvl/internal/travelmcp"
)

// These read-only capabilities share the sources scope of the search they
// describe. No searches, probes or external tools are needed for discovery.
func (s *Server) registerCatalogTools() {
	for name, description := range map[string]string{
		"providers_list": "List providers, sellers, direct detail capabilities and hotel sorting coverage. Pass hotel dates for monthly_sources usable in sources. Read observed_sellers for actual sellers. Use list_providers for optional extensions.",
		"list_filters":   "List shared search parameters, filters and hotel sorting capabilities by source. Distinguish upstream ordering before pagination from ranking only fetched results.",
		"list_amenities": "List accommodation amenities by provider, including OpenBNB labels, descriptions and usage.",
	} {
		props := map[string]Property{
			"category": {Type: "string", Description: "hotels, flights, ground or cars. Omit for all categories in providers_list. Filters default to hotels."},
			"sources":  {Type: "array", Items: &Property{Type: "string"}, Description: "Optional acquisition source IDs."},
			"provider": {Type: "string", Description: "Limit to a single source within the selected scope."},
		}
		output := schemaObject()
		if name == "list_amenities" {
			props["category"] = Property{Type: "string", Description: "Only hotels supports amenity discovery."}
		}
		if name == "providers_list" {
			output = providersListOutputSchema()
			props["check_in"] = Property{Type: "string", Description: "Optional YYYY-MM-DD, paired with check_out."}
			props["check_out"] = Property{Type: "string", Description: "Optional YYYY-MM-DD, paired with check_in."}
		}
		s.toolDefs[name] = ToolDef{Name: name, Description: description, InputSchema: InputSchema{Type: "object", Properties: props}, OutputSchema: output, Annotations: &ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true}}
		s.handlers[name] = s.wrapHandler(name, func(ctx context.Context, args map[string]any, _ ElicitFunc, _ SamplingFunc, _ ProgressFunc) ([]ContentBlock, any, error) {
			return s.sourceCatalog(ctx, name, args)
		})
	}
	// Keep older callers working without advertising a second catalogue.
	alias := s.toolDefs["providers_list"]
	alias.Name = "list_sources"
	s.toolDefs[alias.Name] = alias
	s.handlers[alias.Name] = s.handlers["providers_list"]
}

type catalogEntry struct {
	ID              string                            `json:"id"`
	Category        sources.Category                  `json:"category"`
	Kind            string                            `json:"kind"`
	Family          string                            `json:"family,omitempty"`
	Configuration   string                            `json:"configuration_status"`
	SearchTools     []string                          `json:"search_tools"`
	Sellers         []string                          `json:"sellers"`
	SellerScope     string                            `json:"seller_scope"`
	SellersComplete bool                              `json:"sellers_complete"`
	SellerParameter string                            `json:"seller_parameter,omitempty"`
	Modes           []string                          `json:"modes,omitempty"`
	SearchMinNights int                               `json:"search_min_nights,omitempty"`
	MonthlyMode     string                            `json:"monthly_mode,omitempty"`
	MonthlyEligible *bool                             `json:"monthly_date_eligible,omitempty"`
	RentalCheckOut  string                            `json:"rental_check_out,omitempty"`
	Minimum         string                            `json:"minimum_stay,omitempty"`
	Eligible        *bool                             `json:"date_eligible,omitempty"`
	MaxRooms        int                               `json:"max_rooms,omitempty"`
	ChildrenInput   string                            `json:"children_input,omitempty"`
	Details         detailCapabilities                `json:"detail_capabilities"`
	Sorting         *sources.HotelSortingCapabilities `json:"sorting_capabilities,omitempty"`
}

func (s *Server) sourceCatalog(ctx context.Context, name string, args map[string]any) ([]ContentBlock, any, error) {
	category := sources.Category(strings.ToLower(strings.TrimSpace(argString(args, "category"))))
	if category == "" && name != "providers_list" {
		category = sources.Hotels
	}
	target := map[sources.Category][]string{
		sources.Hotels:  {"search_accommodations", "search_hotels"},
		sources.Flights: {"search_flights"},
		sources.Ground:  {"search_ground"},
		sources.Cars:    {"search_cars"},
	}
	if category != "" && len(target[category]) == 0 || name == "list_amenities" && category != sources.Hotels {
		return nil, nil, fmt.Errorf("invalid category %q for %s", category, name)
	}
	ci, co := argString(args, "check_in"), argString(args, "check_out")
	if ci != "" || co != "" {
		start, e1 := time.Parse(time.DateOnly, ci)
		end, e2 := time.Parse(time.DateOnly, co)
		if e1 != nil || e2 != nil || !end.After(start) {
			return nil, nil, fmt.Errorf("use YYYY-MM-DD for check_in and a later check_out")
		}
	}
	ids, err := sources.Normalize(sources.From(ctx), category)
	if err != nil {
		return nil, nil, err
	}
	if id := argString(args, "provider"); id != "" {
		ids, err = sources.Normalize([]string{id}, category)
		if err != nil {
			return nil, nil, err
		}
		if len(ids) == 0 || !sources.Selected(ctx, ids[0]) {
			return nil, nil, fmt.Errorf("provider must select one of the requested sources")
		}
	}
	entries := []catalogEntry{}
	perSource := map[string][]string{}
	sortingBySource := map[string]sources.HotelSortingCapabilities{}
	byAmenity := map[string][]string{}
	for _, c := range []sources.Category{sources.Hotels, sources.Flights, sources.Ground, sources.Cars} {
		if category != "" && c != category {
			continue
		}
		for _, id := range sources.Valid(c) {
			if !sources.Allows(ids, id) {
				continue
			}
			switch name {
			case "list_amenities":
				perSource[id] = sources.ListAmenities(id)
				for _, key := range perSource[id] {
					byAmenity[key] = append(byAmenity[key], id)
				}
			case "list_filters":
				perSource[id] = slices.DeleteFunc(searchFilters(c, id), func(key string) bool { return c != sources.Hotels && key == "currency" })
				if c == sources.Hotels {
					sortingBySource[id] = sources.HotelSortCapabilities(id)
				}
			case "providers_list":
				entry := catalogEntry{
					ID: id, Category: c, Kind: channelKind(id), Family: sources.Family(id),
					Configuration: s.configurationStatus(id), SearchTools: target[c],
					Details: sourceDetailCapabilities(c, id),
				}
				if c == sources.Flights && (id == "google_flights" || id == "pricewin") {
					entry.SearchTools = []string{"search_flights", "search_dates"}
				}
				entry.Sellers, entry.SellerScope = catalogSellers(c, id)
				entry.SellersComplete = entry.SellerScope == "full"
				if id == "hotelscombined" {
					entry.SellerParameter = "hotelscombined_sites"
				}
				if c == sources.Ground {
					entry.Modes = ground.ProviderModes(id)
				}
				if c == sources.Hotels {
					capabilities := sources.HotelSortCapabilities(id)
					entry.Sorting = &capabilities
					switch id {
					case "hotelscombined":
						entry.MaxRooms, entry.ChildrenInput = 1, "unsupported"
					case "google_hotels":
						entry.ChildrenInput = "ages"
					case "openbnb", "anyplace":
						entry.MaxRooms, entry.ChildrenInput = 1, "count_only"
					}
				}
				if c == sources.Hotels && (hotels.MonthlyOnlyProvider(id) || id == "flatio") {
					entry.MonthlyMode = "mixed"
					if hotels.MonthlyOnlyProvider(id) {
						entry.MonthlyMode = "monthly_only"
						entry.Minimum = "calendar_month"
						entry.SearchMinNights = hotels.MonthlySearchMinNights
					}
					if ci != "" {
						ok := hotels.MonthlyStayEligible(ci, co)
						entry.MonthlyEligible = &ok
						entry.RentalCheckOut = hotels.MonthlyComparisonCheckOut(ci, co)
						if entry.MonthlyMode == "monthly_only" {
							entry.Eligible = &ok
						}
					}
				}
				entries = append(entries, entry)
			}
		}
	}
	result := map[string]any{}
	var note string
	switch name {
	case "providers_list":
		return providersListReply(entries)
	case "list_amenities":
		result["amenities"], result["by_source"] = byAmenity, perSource
		note = "Use these names in amenities. Empty lists mean no verified search filter. A requested filter alone does not confirm a room feature."
		if _, ok := perSource["openbnb"]; ok {
			result["details_by_source"] = map[string]any{"openbnb": sources.OpenBNBAmenities()}
			result["usage"] = "Use comma-separated names such as wifi,washer in amenities. OpenBNB requests them together. Check relaxed_amenities and amenity_match_status because Airbnb can drop filters. Verify the actual amenities and access conditions with get_details."
		}
	case "list_filters":
		def := s.toolDefs[target[category][0]]
		result["tool"], result["parameters"], result["by_source"] = def.Name, def.InputSchema, perSource
		result["request_currency"] = sources.RequestUSD
		note = "Search requests ask for USD where supported. Quotes retain the currency actually returned. by_source lists supported upstream inputs. Other options may apply locally, during verification, or only to specific sources."
		if category == sources.Hotels {
			note = "Nightly budgets default to USD. by_source lists upstream filters where supported for the market. Search checks returned prices again."
			result["sorting_by_source"] = sortingBySource
			note += " sorting_by_source lists implemented source orders before source page limits. Their price_basis can differ from complete stay cost. Search ordering_by_source reports the requested order's scope; neither scope guarantees complete inventory coverage."
		}
		if _, ok := perSource["openbnb"]; ok {
			note += " OpenBNB uses children_ages only to count children. Individual ages are not sent. Supply infants and pets separately. Check the quoted dates and any relaxed amenities for each listing."
		}
	}
	result["note"] = note
	blocks, err := buildAnnotatedContentBlocks(note, result)
	return blocks, result, err
}

func channelKind(id string) string {
	switch id {
	case cars.ProviderSkyscanner, "google_hotels", "trivago", "hometogo", "hotelscombined", "pricewin", "google_flights", "kiwi", "skiplagged", "virail", "go2trip", "12go", "trainline", "distribusion", "ferryhopper":
		return "aggregator"
	case "transitous", "rome2rio", "swiss_transport", "vr":
		return "planner"
	case "external":
		return "group"
	case "openstreetmap-hotels":
		return "directory"
	case "vrbo", "sncf":
		return "unavailable"
	default:
		return "direct"
	}
}

func (s *Server) configurationStatus(id string) string {
	if providers.IsForkSource(id) {
		return travelmcp.ConfigurationStatus(id)
	}
	switch id {
	case cars.ProviderSkyscanner:
		if cars.HasSkyscannerKey() {
			return "configured"
		}
		return "requires_key"
	case "vrbo":
		return "not_implemented"
	case "sncf":
		return "status_only"
	case "external":
		return "group"
	case "airbnb", "openstreetmap-hotels":
		if s.providerRegistry == nil {
			return "not_configured"
		}
		if !s.providerRegistry.IsEnabled(id) {
			return "disabled"
		}
		return "configured"
	case "distribusion":
		if !ground.HasDistribusionKey() {
			return "not_configured"
		}
	case "afklm":
		if strings.TrimSpace(os.Getenv("AFKLM_KEY")) != "" {
			return "configured"
		}
		return "requires_key"
	case "booking":
		return "conditional"
	case "transavia":
		if strings.TrimSpace(os.Getenv("TRANSAVIA_API_KEY")) == "" {
			return "not_configured"
		}
		return "configured"
	case "expedia", "easyjet", "vueling", "norwegian":
		if strings.TrimSpace(os.Getenv(strings.ToUpper(id)+"_API_BASE")) == "" {
			return "not_configured"
		}
		if id != "expedia" {
			return "configured"
		}
	}
	return "built_in"
}

// Only claim verified native request fields. Post-search checks and ranking
// controls remain in the unified tool schema returned by list_filters.
func searchFilters(c sources.Category, id string) []string {
	if channelKind(id) == "unavailable" || id == "external" {
		return []string{}
	}
	var fields string
	switch c {
	case sources.Cars:
		if id == cars.ProviderSkyscanner {
			fields = "pickup_location dropoff_location pickup_date dropoff_date pickup_time dropoff_time driver_age passengers"
		}
	case sources.Hotels:
		const dated = "location check_in check_out guests currency"
		switch id {
		case "google_hotels":
			fields = dated + " children_ages rooms brands special_offers min_price max_price stars min_rating max_distance free_cancellation refundable_required property_type eco_certified max_pages sort"
		case "openbnb":
			fields = dated + " children_ages infants pets min_price max_price max_total_price min_rating min_review_count min_bedrooms min_beds min_bathrooms property_type room_type" +
				" sort sort_order max_pages target_results cursor superhost instant_book guest_favorite luxe private_bathroom host_languages" +
				" place_id ne_lat ne_lng sw_lat sw_lng date_flexibility_days discover_partial_stays min_partial_nights max_partial_searches"
		case "pricewin":
			fields = dated + " hotel_name area rooms children_ages min_price max_price max_pages"
		case "hotelscombined":
			fields = "location check_in check_out guests stars sort min_rating property_type max_pages free_cancellation refundable_required hotelscombined_sites hotelscombined_excluded_sites hotelscombined_types hotelscombined_styles hotelscombined_deals"
		case "agoda":
			fields = dated + " rooms children_ages sort sort_order"
		case "trivago":
			fields = dated + " rooms children_ages min_price max_price stars min_rating free_cancellation refundable_required"
		case "booking":
			fields = dated + " rooms children_ages sort"
		case "hostelworld":
			fields = dated + " hostelworld_inventory max_pages sort"
		case "expedia", "airbnb":
			fields = dated
		case "anyplace":
			fields = "location check_in check_out guests infants pets room_type property_type sort max_pages"
		case "housinganywhere":
			fields = "location check_in check_out currency room_type min_bedrooms sort sort_order max_pages"
		case "uniplaces":
			fields = "location check_in check_out guests room_type sort sort_order max_pages"
		case "wunderflats":
			fields = "location max_pages"
		case "landing":
			fields = "location check_in check_out min_bedrooms min_bathrooms pets min_price max_price min_rating sort sort_order max_pages"
		case "blueground":
			fields = "location check_in check_out currency min_bedrooms max_pages"
		case "spotahome":
			fields = "location check_in check_out guests sort max_pages"
		case "flatio":
			fields = "location check_in check_out guests sort max_pages property_type room_type min_bedrooms instant_book pets"
		default:
			fields = "location"
		}
		switch id {
		case "hotelscombined", "agoda", "booking", "anyplace", "housinganywhere", "uniplaces", "wunderflats", "blueground", "spotahome", "flatio":
			fields += " min_price max_price"
		}
		if len(sources.ListAmenities(id)) > 0 {
			fields += " amenities"
		}
	case sources.Flights:
		fields = "origin destination departure_date adults"
		switch id {
		case "google_flights":
			fields += " return_date cabin_class max_stops sort_by alliances depart_after depart_before max_price max_duration exclude_basic less_emissions carry_on_bags checked_bags currency airline"
		case "kiwi":
			fields += " return_date cabin_class sort_by currency"
		case "skiplagged":
			fields += " return_date cabin_class sort_by max_stops currency depart_after depart_before max_duration"
		case "afklm":
			fields += " return_date cabin_class currency"
		case "ryanair":
			// Fare Finder accepts no passenger count.
			fields = "origin destination departure_date currency"
		case "easyjet", "vueling", "norwegian":
			fields += " currency"
		case "go2trip":
			fields += " return_date cabin_class"
		case "virail":
			fields += " currency"
		case "pricewin":
			fields += " cabin_class"
		}
	case sources.Ground:
		fields = "from to"
		if id != "rome2rio" {
			fields += " date"
		}
		switch id {
		case "flixbus":
			fields += " adults currency max_price"
		case "virail":
			fields += " adults currency"
		case "12go":
			fields += " adults"
		case "regiojet":
			fields += " currency max_price"
		case "distribusion", "eurostar", "eurostar snap":
			fields += " currency"
		}
	}
	result := strings.Fields(fields)
	slices.Sort(result)
	return result
}
