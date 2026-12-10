package mcp

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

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
		"list_sources":   "List acquisition channels and their configuration. Optionally check stay dates for monthly rentals.",
		"list_filters":   "List shared search parameters and which filters each source supports before local evaluation.",
		"list_amenities": "List normalized accommodation filters and the sources that can apply each during search.",
	} {
		props := map[string]Property{
			"category": {Type: "string", Description: "hotels, flights or ground. Defaults to all for list_sources and hotels otherwise."},
			"sources":  {Type: "array", Items: &Property{Type: "string"}, Description: "Optional acquisition source IDs."},
			"provider": {Type: "string", Description: "Limit to a single source within the selected scope."},
		}
		if name == "list_sources" {
			props["check_in"] = Property{Type: "string", Description: "Optional YYYY-MM-DD, paired with check_out."}
			props["check_out"] = Property{Type: "string", Description: "Optional YYYY-MM-DD, paired with check_in."}
		}
		s.toolDefs[name] = ToolDef{Name: name, Description: description, InputSchema: InputSchema{Type: "object", Properties: props}, OutputSchema: schemaObject(), Annotations: &ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true}}
		s.handlers[name] = s.wrapHandler(name, func(ctx context.Context, args map[string]any, _ ElicitFunc, _ SamplingFunc, _ ProgressFunc) ([]ContentBlock, any, error) {
			return s.sourceCatalog(ctx, name, args)
		})
	}
}

type catalogEntry struct {
	ID            string           `json:"id"`
	Category      sources.Category `json:"category"`
	Kind          string           `json:"kind"`
	Family        string           `json:"family,omitempty"`
	Configuration string           `json:"configuration_status"`
	Modes         []string         `json:"modes,omitempty"`
	Minimum       string           `json:"minimum_stay,omitempty"`
	Eligible      *bool            `json:"date_eligible,omitempty"`
	MaxRooms      int              `json:"max_rooms,omitempty"`
	ChildrenInput string           `json:"children_input,omitempty"`
}

func (s *Server) sourceCatalog(ctx context.Context, name string, args map[string]any) ([]ContentBlock, any, error) {
	category := sources.Category(strings.ToLower(strings.TrimSpace(argString(args, "category"))))
	if category == "" && name != "list_sources" {
		category = sources.Hotels
	}
	target := map[sources.Category]string{sources.Hotels: "search_accommodations", sources.Flights: "search_flights", sources.Ground: "search_ground"}
	if category != "" && target[category] == "" || name == "list_amenities" && category != sources.Hotels {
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
	var entries []catalogEntry
	perSource := map[string][]string{}
	byAmenity := map[string][]string{}
	for _, c := range []sources.Category{sources.Hotels, sources.Flights, sources.Ground} {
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
				perSource[id] = slices.DeleteFunc(searchFilters(c, id), func(key string) bool { return key == "currency" })
			case "list_sources":
				entry := catalogEntry{ID: id, Category: c, Kind: channelKind(id), Family: sources.Family(id), Configuration: s.configurationStatus(id)}
				if c == sources.Ground {
					entry.Modes = ground.ProviderModes(id)
				}
				if c == sources.Hotels {
					switch id {
					case "hotelscombined":
						entry.MaxRooms, entry.ChildrenInput = 1, "unsupported"
					case "ghotels":
						entry.MaxRooms, entry.ChildrenInput = 1, "ages"
					case "openbnb":
						entry.MaxRooms, entry.ChildrenInput = 1, "count_only"
					}
				}
				if c == sources.Hotels && hotels.MonthlyOnlyProvider(id) {
					entry.Minimum = "calendar_month"
					if ci != "" {
						ok := hotels.MonthlyStayEligible(ci, co)
						entry.Eligible = &ok
					}
				}
				entries = append(entries, entry)
			}
		}
	}
	result := map[string]any{}
	var note string
	switch name {
	case "list_sources":
		result["sources"] = entries
		note = "Configuration is not a live health check. Date eligibility is a preliminary check. Individual listings can require longer stays."
	case "list_amenities":
		result["amenities"], result["by_source"] = byAmenity, perSource
		note = "Use these names in amenities. Empty lists mean no verified search filter. A requested filter alone does not confirm a room feature."
	case "list_filters":
		def := s.toolDefs[target[category]]
		result["tool"], result["parameters"], result["by_source"] = def.Name, def.InputSchema, perSource
		result["request_currency"] = sources.RequestUSD
		note = "Search requests ask for USD where supported. Quotes retain the currency actually returned. by_source lists supported upstream inputs. Other options may apply locally, during verification, or only to specific sources."
	}
	result["note"] = note
	blocks, err := buildAnnotatedContentBlocks(note, result)
	return blocks, result, err
}

func channelKind(id string) string {
	switch id {
	case "google_hotels", "ghotels", "trivago", "hometogo", "hotelscombined", "pricewin", "google_flights", "kiwi", "skiplagged", "virail", "go2trip", "12go", "trainline", "distribusion", "ferryhopper":
		return "aggregator"
	case "transitous", "rome2rio", "swiss_transport", "vr":
		return "planner"
	case "external":
		return "group"
	case "openstreetmap-hotels":
		return "directory"
	case "hostelworld", "vrbo", "sncf":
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
	case "hostelworld", "vrbo":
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
	case sources.Hotels:
		const dated = "location check_in check_out guests currency"
		switch id {
		case "google_hotels":
			fields = dated + " children_ages rooms min_price max_price stars min_rating max_distance free_cancellation refundable_required property_type eco_certified max_pages"
		case "openbnb":
			fields = dated + " min_price max_price min_rating min_bedrooms min_beds min_bathrooms property_type room_type sort max_pages superhost instant_book"
		case "ghotels":
			fields = dated + " children_ages min_price max_price min_rating property_type stars sort free_cancellation refundable_required eco_certified"
		case "pricewin":
			fields = dated + " rooms children_ages min_price max_price max_pages"
		case "hotelscombined":
			// Only USD quotes are parsed. Price limits are checked locally.
			fields = "location check_in check_out guests stars sort min_rating property_type max_pages free_cancellation refundable_required hotelscombined_sites hotelscombined_excluded_sites hotelscombined_types hotelscombined_styles hotelscombined_deals"
		case "agoda", "trivago":
			fields = dated + " rooms children_ages"
		case "booking", "expedia", "airbnb":
			fields = dated
		case "housinganywhere":
			fields = "location sort"
		default:
			fields = "location"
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
