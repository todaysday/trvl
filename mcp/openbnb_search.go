package mcp

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode"

	"github.com/MikkoParkkola/trvl/internal/hotels"
)

// Mirrors HOST_LANGUAGES in the OpenBNB integrate/community search filters.
const openBNBHostLanguages = "af ar bg ca cs da de el en es eu fa fi fil fr gl he hi hr hu id it ja km ko lo ms nl no pa pl pt ro ru sgn sk sv sw te th tl tr uk vi zh"

// applyOpenBNBSearchOptions validates the fork's optional arguments before
// starting any providers. Keep omitted fields distinct from zero-valued inputs.
func applyOpenBNBSearchOptions(args map[string]any, opts *hotels.HotelSearchOptions) error {
	for _, field := range []struct {
		name  string
		to    *string
		limit int
	}{
		{"place_id", &opts.PlaceID, 512},
		{"cursor", &opts.Cursor, 8192},
	} {
		if _, ok := args[field.name]; !ok {
			continue
		}
		s := argString(args, field.name)
		if strings.TrimSpace(s) == "" || len(s) > field.limit || strings.IndexFunc(s, unicode.IsControl) >= 0 {
			return fmt.Errorf("%s must be nonempty and at most %d bytes without control characters", field.name, field.limit)
		}
		*field.to = s
	}
	for _, field := range []struct {
		name string
		to   *bool
	}{
		{"guest_favorite", &opts.GuestFavorite},
		{"luxe", &opts.Luxe},
		{"private_bathroom", &opts.PrivateBathroom},
		{"discover_partial_stays", &opts.DiscoverPartialStays},
	} {
		if raw, exists := args[field.name]; exists {
			v, ok := raw.(bool)
			if !ok {
				return fmt.Errorf("%s must be a boolean", field.name)
			}
			*field.to = v
		}
	}
	const maxSafe = 1<<53 - 1
	for _, field := range []struct {
		name     string
		to       *int
		min, max float64
	}{
		{"infants", &opts.Infants, 0, maxSafe},
		{"pets", &opts.Pets, 0, maxSafe},
		{"min_review_count", &opts.MinReviewCount, 0, maxSafe},
		{"target_results", &opts.TargetResults, 1, 100},
		{"date_flexibility_days", &opts.DateFlexibilityDays, 0, 14},
		{"min_partial_nights", &opts.MinPartialNights, 1, maxSafe},
		{"max_partial_searches", &opts.MaxPartialSearches, 1, 8},
	} {
		if _, ok := args[field.name]; !ok {
			continue
		}
		v := argFloat(args, field.name, math.NaN())
		if v != math.Trunc(v) || v < field.min || v > field.max || v > math.MaxInt {
			return fmt.Errorf("%s must be an integer from %.0f to %.0f", field.name, field.min, field.max)
		}
		*field.to = int(v)
	}
	if _, ok := args["max_total_price"]; ok {
		v := argFloat(args, "max_total_price", math.NaN())
		if math.IsNaN(v) || v < 0 || v > maxSafe {
			return fmt.Errorf("max_total_price must be a finite non-negative total up to %d", int64(maxSafe))
		}
		opts.MaxTotalPrice = &v
	}
	switch opts.DateFlexibilityDays {
	case 0, 1, 2, 3, 7, 14:
	default:
		return fmt.Errorf("date_flexibility_days must be 0, 1, 2, 3, 7, or 14")
	}
	if !opts.DiscoverPartialStays && (opts.MinPartialNights > 0 || opts.MaxPartialSearches > 0) {
		return fmt.Errorf("min_partial_nights and max_partial_searches require discover_partial_stays")
	}
	if opts.DiscoverPartialStays && opts.Cursor != "" {
		return fmt.Errorf("discover_partial_stays cannot be combined with cursor")
	}
	onlyOpenBNB := len(opts.Sources) == 1 && opts.Sources[0] == "openbnb"
	if opts.Cursor != "" && !onlyOpenBNB {
		return fmt.Errorf(`cursor requires sources=["openbnb"] to resume only that provider`)
	}
	if _, ok := args["max_pages"]; ok && (onlyOpenBNB || opts.TargetResults > 0 || opts.Cursor != "") {
		pages := argFloat(args, "max_pages", math.NaN())
		if pages != math.Trunc(pages) || pages < 1 || pages > 5 {
			return fmt.Errorf("OpenBNB max_pages must be an integer from 1 to 5")
		}
		if opts.Cursor != "" && opts.TargetResults == 0 && pages > 1 {
			return fmt.Errorf("cursor with max_pages above 1 requires target_results")
		}
	}
	if _, ok := args["sort_order"]; ok {
		direction := strings.ToLower(strings.TrimSpace(argString(args, "sort_order")))
		if direction != "asc" && direction != "desc" {
			return fmt.Errorf("sort_order must be asc or desc")
		}
		switch opts.Sort {
		case "price", "expensive":
			opts.Sort = "price"
			if direction == "desc" {
				opts.Sort = "expensive"
			}
		case "rating", "nightly_price", "total_price", "review_count", "nights_covered", "newest", "popularity":
		default:
			return fmt.Errorf("sort_order requires an explicit price, expensive, nightly_price, total_price, rating, review_count, nights_covered, newest or popularity sort")
		}
		opts.SortOrder = direction
	}
	if raw, ok := args["host_languages"]; ok {
		var codes []string
		switch list := raw.(type) {
		case []string:
			codes = slices.Clone(list)
		case []any:
			codes = argStringSlice(args, "host_languages")
			if len(codes) != len(list) {
				return fmt.Errorf("host_languages must contain only language codes")
			}
		default:
			return fmt.Errorf("host_languages must be an array of language codes")
		}
		supported := strings.Fields(openBNBHostLanguages)
		for i, code := range codes {
			codes[i] = strings.ToLower(strings.TrimSpace(code))
			if !slices.Contains(supported, codes[i]) {
				return fmt.Errorf("unsupported host_languages code %q", code)
			}
		}
		slices.Sort(codes)
		opts.HostLanguages = slices.Compact(codes)
	}
	if err := applyOpenBNBBounds(args, opts); err != nil {
		return err
	}
	// An explicit map area or place can lie outside the named city.
	// Leave the default city cap alone for mixed-provider searches.
	if _, explicit := args["max_distance"]; !explicit && onlyOpenBNB && (opts.NELat != nil || opts.PlaceID != "") {
		opts.MaxDistanceKm = 0
	}
	return nil
}

func applyOpenBNBBounds(args map[string]any, opts *hotels.HotelSearchOptions) error {
	count := 0
	for _, field := range []struct {
		name  string
		to    **float64
		limit float64
	}{
		{"ne_lat", &opts.NELat, 90}, {"ne_lng", &opts.NELng, 180},
		{"sw_lat", &opts.SWLat, 90}, {"sw_lng", &opts.SWLng, 180},
	} {
		if _, ok := args[field.name]; ok {
			v := argFloat(args, field.name, math.NaN())
			if math.IsNaN(v) || math.Abs(v) > field.limit {
				return fmt.Errorf("%s must be a number between -%.0f and %.0f", field.name, field.limit, field.limit)
			}
			*field.to = &v
			count++
		}
	}
	if count == 0 {
		return nil
	}
	if count != 4 {
		return fmt.Errorf("map bounds require ne_lat, ne_lng, sw_lat and sw_lng together")
	}
	// Do not order the longitudes. A box may cross the antimeridian.
	if *opts.NELat < *opts.SWLat {
		return fmt.Errorf("ne_lat must be greater than or equal to sw_lat")
	}
	return nil
}
