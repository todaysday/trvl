package sources

import (
	"os"
	"slices"
	"strings"
)

const (
	OrderingUpstreamBeforePagination = "upstream_before_pagination"
	OrderingFetchedResults           = "fetched_results"
)

// HotelSourceOrder describes a verified order implemented by an adapter. Price
// orders use the source's own published basis, which need not be the eventual
// complete stay cost. They do not imply complete inventory coverage.
type HotelSourceOrder struct {
	Sort        string `json:"sort"`
	SortOrder   string `json:"sort_order"`
	SourceOrder string `json:"source_order"`
	PriceBasis  string `json:"price_basis,omitempty"`
}

type HotelSortingCapabilities struct {
	UpstreamOrders []HotelSourceOrder `json:"upstream_orders"`
	FallbackScope  string             `json:"fallback_scope"`
	Limitations    []string           `json:"limitations,omitempty"`
}

// HotelOrdering describes this requested order, independently of provider
// success and page coverage. Callers must combine it with actual source status.
// SourceOrder can be present with fetched_results: in that case the source
// preselected by an advertised price, but the requested price basis is only
// ranked among fetched rows. Neither scope claims all-market completeness.
type HotelOrdering struct {
	Sort             string   `json:"sort"`
	SortOrder        string   `json:"sort_order"`
	Scope            string   `json:"scope"`
	SourceOrder      string   `json:"source_order,omitempty"`
	SourcePriceBasis string   `json:"source_price_basis,omitempty"`
	Limitations      []string `json:"limitations,omitempty"`
}

// HotelOrderingContext identifies the route when a provider has separate
// dated and undated adapters. Omitting it is conservative for those providers.
type HotelOrderingContext struct {
	Dated bool
}

// NormalizeHotelSort is shared by source requests and coverage reporting.
// Keep cheapest distinct from explicit price: the final local cheapest ranking
// also prioritizes verified/comparable prices. Unknown keys and directions are
// retained, so they cannot accidentally acquire an upstream-order guarantee.
func NormalizeHotelSort(sort, order string) (string, string) {
	sort = strings.ToLower(strings.TrimSpace(sort))
	order = strings.ToLower(strings.TrimSpace(order))
	defaultOrder := ""
	switch sort {
	case "", "cheapest":
		sort, defaultOrder = "cheapest", "asc"
	case "price", "nightly_price", "total_price", "distance":
		defaultOrder = "asc"
	case "expensive", "price_high_to_low":
		sort, defaultOrder = "price", "desc"
	case "price_low_to_high":
		sort, defaultOrder = "price", "asc"
	case "ratings":
		sort, defaultOrder = "rating", "desc"
	case "recent", "most_recent":
		sort, defaultOrder = "newest", "desc"
	case "top_picks":
		sort = "recommended"
	case "rating", "review_count", "stars", "nights_covered", "newest", "popularity":
		defaultOrder = "desc"
	}
	if order == "" {
		order = defaultOrder
	}
	return sort, order
}

// HotelSortCapabilities lists implemented source controls, not every control a
// website might support. The public Flatio menu and Spotahome sort module were
// reviewed on 2026-12-11; Blueground/Wunderflats listing contracts did not expose
// a verified order selector. Trivago's public MCP search schema has no sort.
//
// Public evidence:
// https://www.flatio.com/s/Berlin
// https://www.spotahome.com/s/berlin/for-rent:apartments
// https://www.theblueground.com/furnished-apartments-berlin-de
// https://wunderflats.com/en/furnished-apartments/berlin
func HotelSortCapabilities(source string) HotelSortingCapabilities {
	cap := HotelSortingCapabilities{
		UpstreamOrders: []HotelSourceOrder{}, FallbackScope: OrderingFetchedResults,
	}
	add := func(sort, order, value, basis string) {
		cap.UpstreamOrders = append(cap.UpstreamOrders, HotelSourceOrder{sort, order, value, basis})
	}
	switch canonical(source) {
	case "anyplace":
		if strings.TrimSpace(os.Getenv("ANYPLACE_BUILD_ID")) != "" {
			cap.Limitations = []string{"legacy_build_id_route_has_no_native_sort"}
			break
		}
		add("price", "asc", "low_to_high", "monthly_rent_before_fees")
		add("popularity", "desc", "popularity", "")
		add("recommended", "", "top_picks", "")
		cap.Limitations = []string{"no_native_descending_price", "native_price_is_not_complete_stay_total"}
	case "flatio":
		add("price", "asc", "cheapest", "source_period_price")
		add("rating", "desc", "bestRated", "")
		add("newest", "desc", "newest", "")
		add("recommended", "", "recommended", "")
		cap.Limitations = []string{"no_native_descending_price", "no_native_ascending_rating"}
	case "spotahome":
		add("price", "asc", "bestPrice", "source_advertised_monthly_rent")
		add("newest", "desc", "recentlyListed", "")
		add("recommended", "", "bestMatch", "")
		cap.Limitations = []string{"no_native_descending_price", "native_price_is_not_complete_stay_total"}
	case "uniplaces":
		add("price", "asc", "price_asc", "advertised_monthly_rent")
		add("price", "desc", "price_desc", "advertised_monthly_rent")
		add("rating", "desc", "ratings", "")
		add("newest", "desc", "recency", "")
		cap.Limitations = []string{"no_native_ascending_rating", "native_price_is_not_complete_stay_total"}
	case "landing":
		add("price", "asc", "price_asc", "source_quoted_rent")
		add("price", "desc", "price_desc", "source_quoted_rent")
		add("rating", "desc", "rating_desc", "")
		add("newest", "desc", "newest", "")
		cap.Limitations = []string{"no_native_ascending_rating", "native_price_is_not_complete_stay_total"}
	case "housinganywhere":
		add("price", "asc", "lowToHigh", "advertised_minimum_monthly_rent")
		add("price", "desc", "highToLow", "advertised_minimum_monthly_rent")
		add("newest", "desc", "mostRecent", "")
		cap.Limitations = []string{"source_order_values_describe_dated_route", "native_price_uses_advertised_minimum_not_selected_date_rent"}
	case "agoda":
		add("price", "asc", "Price/Asc", "source_advertised_price")
		add("price", "desc", "Price/Desc", "source_advertised_price")
		add("rating", "desc", "AllGuestsReviewScore/Desc", "")
		cap.Limitations = []string{"no_native_ascending_rating"}
	case "booking":
		add("price", "asc", "price", "source_advertised_price")
		add("rating", "desc", "review_score_and_price", "")
		add("distance", "asc", "distance", "")
		cap.Limitations = []string{"no_native_descending_price", "no_native_ascending_rating", "rating_order_has_price_tiebreaker"}
	case "ghotels":
		add("price", "asc", "LOWEST_PRICE", "source_advertised_price")
		add("rating", "desc", "HIGHEST_RATING", "")
		add("review_count", "desc", "MOST_REVIEWED", "")
		cap.Limitations = []string{"no_native_descending_price", "no_native_ascending_rating"}
	case "hotelscombined":
		add("price", "asc", "price_a", "displayed_nightly_price")
		add("price", "desc", "price_b", "displayed_nightly_price")
		add("rating", "desc", "userrating_b", "")
		add("stars", "desc", "stars_b", "")
		add("distance", "asc", "distance_a", "")
		cap.Limitations = []string{"no_native_ascending_rating", "no_native_ascending_stars", "no_native_descending_distance"}
	case "trivago":
		cap.Limitations = []string{"public_search_schema_has_no_sort_argument"}
	case "openbnb":
		cap.Limitations = []string{"bridge_sorts_cards_after_source_pagination"}
	case "blueground":
		cap.Limitations = []string{"no_verified_native_sort_contract", "bounded_source_pages_or_detail_hops"}
	case "wunderflats":
		cap.Limitations = []string{"no_verified_native_sort_contract", "bounded_source_pages"}
	case "google_hotels":
		add("price", "asc", "8", "source_advertised_price")
		add("rating", "desc", "3", "")
		cap.Limitations = []string{"native_order_depends_on_area_search_scope", "property_search_uses_source_default_order"}
	default:
		cap.Limitations = []string{"no_verified_native_sort_contract"}
	}
	return cap
}

func HotelOrderingFor(source, sort, order string, context ...HotelOrderingContext) HotelOrdering {
	source = canonical(source)
	rawSort := strings.ToLower(strings.TrimSpace(sort))
	rawOrder := strings.ToLower(strings.TrimSpace(order))
	sort, order = NormalizeHotelSort(sort, order)
	cap := HotelSortCapabilities(source)
	result := HotelOrdering{Sort: sort, SortOrder: order, Scope: OrderingFetchedResults, Limitations: cap.Limitations}
	key := sort
	if key == "cheapest" || key == "nightly_price" || key == "total_price" {
		key = "price"
	}
	if rawSort == "" && rawOrder == "" && hotelSortMember(source, "booking", "hotelscombined", "uniplaces", "landing", "housinganywhere") {
		result.Limitations = append(result.Limitations, "implicit_default_keeps_source_discovery_order")
		return result
	}
	if source == "google_hotels" {
		// Area and by-name fallback requests can share the same result status.
		// Catalog controls are known, but source status alone cannot establish
		// which route supplied the answer. Do not infer it from the sort key.
		result.Limitations = append(result.Limitations, "source_search_scope_not_confirmed")
		return hotelOrderingFallback(result)
	}
	// This bridge accepts a smaller vocabulary than the shared native
	// normalizer. Do not advertise source ordering for an alias it ignores.
	if source == "ghotels" && !hotelSortMember(rawSort, "", "price", "cheapest", "nightly_price", "total_price", "rating", "review_count") {
		result.Limitations = append(result.Limitations, "sort_alias_not_supported_by_source_adapter")
		return hotelOrderingFallback(result)
	}
	for _, upstream := range cap.UpstreamOrders {
		if upstream.Sort != key || upstream.SortOrder != order {
			continue
		}
		result.Scope, result.SourceOrder, result.SourcePriceBasis = OrderingUpstreamBeforePagination, upstream.SourceOrder, upstream.PriceBasis
		if source == "housinganywhere" {
			if len(context) == 0 {
				result.Scope, result.SourceOrder = OrderingFetchedResults, ""
				result.Limitations = append(result.Limitations, "dated_route_context_not_supplied")
			} else if !context[0].Dated {
				switch upstream.SourceOrder {
				case "lowToHigh":
					result.SourceOrder = "production_listings_price_low_to_high"
				case "highToLow":
					result.SourceOrder = "production_listings_price_high_to_low"
				case "mostRecent":
					result.SourceOrder = "production_listings_most_recent"
				}
			}
			if key == "price" {
				result.Scope = OrderingFetchedResults
			}
		}
		if sort == "total_price" {
			// A source price selector does not establish a complete contractual
			// total including every mandatory fee. Keep the native preselection
			// visible without attributing that stronger ranking to the source.
			result.Scope = OrderingFetchedResults
			if !slices.Contains(result.Limitations, "native_price_is_not_complete_stay_total") {
				result.Limitations = append(result.Limitations, "native_price_is_not_complete_stay_total")
			}
		}
		return result
	}
	result.Limitations = append(result.Limitations, "requested_order_has_no_verified_native_control")
	return hotelOrderingFallback(result)
}

func hotelOrderingFallback(result HotelOrdering) HotelOrdering {
	if result.Sort == "newest" || result.Sort == "popularity" {
		result.Limitations = append(result.Limitations, "requested_order_not_comparable_locally_source_order_preserved")
	}
	return result
}

func hotelSortMember(value string, choices ...string) bool {
	for _, choice := range choices {
		if choice == value {
			return true
		}
	}
	return false
}
