// Google Hotels list and detail RPC. Protocol adapted from ghotels.
// See GOOGLE_HOTELS_LICENSE.txt for attribution and license.
package hotels

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/batchexec"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

const GoogleEntityNamespace = "google_entity_key"

// GooglePlacePin narrows a neutral query to a particular location. These
// identifiers belong to a destination, not to a hotel or an Airbnb place.
type GooglePlacePin struct {
	KGMID, FID, Name string
}

var googleRPCAmenities = map[string]int{
	"PARKING": 1, "INDOOR_POOL": 4, "OUTDOOR_POOL": 5, "POOL": 6, "GYM": 7,
	"RESTAURANT": 8, "BREAKFAST": 9, "SPA": 10, "BEACH_ACCESS": 11, "KID_FRIENDLY": 12,
	"BAR": 15, "PET_FRIENDLY": 19, "ROOM_SERVICE": 22, "WIFI": 35, "AIR_CONDITIONED": 40,
	"ALL_INCLUSIVE": 52, "WHEELCHAIR_ACCESSIBLE": 53, "EV_CHARGER": 61,
}

// Brand family alone is insufficient except for the single-brand Four Seasons.
var googleRPCBrands = map[string][]any{
	"IHG":          {17, []int{125, 52, 42, 282, 64, 56, 87, 2, 127, 298}},
	"BEST_WESTERN": {18, []int{155, 104, 105, 254, 255, 107}},
	"CHOICE":       {20, []int{63, 112, 27, 113, 82, 78, 23, 293}},
	"HILTON":       {28, []int{114, 7, 151, 81, 88, 115, 71, 95, 54, 36, 77, 295, 285, 286, 41}},
	"ACCOR":        {33, []int{8, 84}},
	"HYATT":        {37, []int{116, 412, 288, 119, 120, 121, 122, 349, 118, 346, 262}},
	"MARRIOTT":     {46, []int{128, 60, 59, 86, 153, 256, 134, 58, 135, 26, 72, 61, 129, 131, 75, 3, 12, 83, 136, 143, 40, 137, 39}},
	"WYNDHAM":      {53, []int{30, 19, 38, 11, 49, 50, 93, 284, 16, 65, 68, 150, 141}},
	"FOUR_SEASONS": {289},
}

func googleRPCPropertyType(t string) int {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "apartment", "villa", "vacation_rental", "vacation_rentals", "entire_apartment":
		return 2
	}
	return 1
}

func googleRPCAmenityIDs(opts HotelSearchOptions) []int {
	names := slices.Clone(opts.Amenities)
	if opts.MustHaveWifi {
		names = append(names, "wifi")
	}
	if opts.MealPlan {
		names = append(names, "breakfast")
	}
	var ids []int
	for _, name := range sources.AmenityValues("google_hotels", names) {
		if id, ok := googleRPCAmenities[name]; ok && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// Some filters exist only on AtySUc. Never silently broaden them with an
// HTML retry, even when the requested page limit exceeds one batch.
func needsGoogleRPC(opts HotelSearchOptions) bool {
	sortKey, _ := sources.NormalizeHotelSort(opts.Sort, opts.SortOrder)
	return opts.GooglePin != nil || len(opts.Brands) > 0 || opts.SpecialOffers ||
		googleRPCPropertyType(opts.PropertyType) == 2 || sortKey == "review_count" || len(googleRPCAmenityIDs(opts)) > 0
}

// GoogleRPCSearch uses one RPC for ordinary discovery. The RPC's display
// amount has no guaranteed nightly unit. Keep HTML for price comparisons,
// named-property lookups, multi-page searches and HTML-only filters.
func GoogleRPCSearch(opts HotelSearchOptions) bool {
	if opts.Rooms > 1 {
		return false
	}
	if needsGoogleRPC(opts) {
		return true
	}
	if opts.MaxPages > 1 || opts.googleLookup || opts.Scope == SearchScopeProperty || opts.propertyQuery != "" ||
		opts.EnrichRooms || opts.Stealth || len(opts.ChildrenAges) > 8 || hotelAdults(opts) > 12 ||
		opts.MinPrice > 0 || opts.MaxPrice > 0 || opts.MaxTotalPrice != nil || SendsGoogleRadius(opts.MaxDistanceKm) ||
		opts.RefundableRequired || opts.Brand != "" || len(opts.Amenities) > 0 ||
		(opts.PropertyType != "" && !strings.EqualFold(opts.PropertyType, "hotel")) {
		return false
	}
	switch nativeHotelOrder(opts) {
	case "price", "cheapest", "expensive":
		return opts.DefaultSort
	}
	return true
}

// The RPC uses different sort numbers from Google's HTML query parameters.
func googleRPCSort(opts HotelSearchOptions) any {
	key, order := sources.NormalizeHotelSort(opts.Sort, opts.SortOrder)
	switch key {
	case "cheapest", "price", "total_price", "nightly_price":
		if order == "asc" && (opts.Sort != "" || opts.SortOrder != "") {
			return 3
		}
	case "rating":
		if order == "desc" {
			return 8
		}
	case "review_count":
		if order == "desc" {
			return 13
		}
	}
	return nil
}

func googleRPCPayload(query string, opts HotelSearchOptions, entityKey string) ([]any, error) {
	if strings.TrimSpace(query) == "" {
		return nil, fmt.Errorf("Google Hotels requires a location")
	}
	if opts.Rooms > 1 || len(opts.ChildrenAges) > 8 || hotelAdults(opts) > 12 || opts.Guests > 0 && len(opts.ChildrenAges) >= opts.Guests {
		return nil, fmt.Errorf("Google Hotels filtered search supports one room, 1–12 adults and up to eight children")
	}
	var party, place, stay, window, entity any
	if entityKey != "" {
		entity = entityKey
	}
	if hotelAdults(opts) != 2 || len(opts.ChildrenAges) > 0 {
		occupants := make([][]int, 0, hotelAdults(opts)+len(opts.ChildrenAges))
		for range hotelAdults(opts) {
			occupants = append(occupants, []int{3})
		}
		for _, age := range opts.ChildrenAges {
			switch {
			case age < 0 || age > 17:
				return nil, fmt.Errorf("child ages must be 0–17")
			case age < 2:
				occupants = append(occupants, []int{0, 1})
			case age <= 12:
				occupants = append(occupants, []int{2, 12})
			default:
				occupants = append(occupants, []int{13, 17})
			}
		}
		party = []any{occupants, 1}
	}
	if p := opts.GooglePin; p != nil {
		if p.KGMID == "" || p.FID == "" || p.Name == "" {
			return nil, fmt.Errorf("Google Hotels location pin requires kgmid, fid and display name")
		}
		place = []any{nil, [][]any{{p.KGMID, nil, nil, nil, nil, p.FID, p.Name}}, []any{}}
	}
	if opts.CheckIn != "" || opts.CheckOut != "" || entityKey != "" {
		in, out, ok := stayDates(opts)
		if !ok {
			return nil, fmt.Errorf("Google Hotels requires a valid stay window")
		}
		date := func(t time.Time) [3]int { return [3]int{t.Year(), int(t.Month()), t.Day()} }
		stay = []any{nil, []any{date(in), date(out), int(out.Sub(in) / (24 * time.Hour))}, nil, nil, nil, []any{nil, len(opts.ChildrenAges)}}
	}
	if place != nil || stay != nil {
		window = []any{place, stay}
	}
	var families [][]any
	for _, brand := range opts.Brands {
		name := strings.ToUpper(strings.NewReplacer(" ", "_", "-", "_").Replace(strings.TrimSpace(brand)))
		family, ok := googleRPCBrands[name]
		if !ok {
			return nil, fmt.Errorf("unknown Google Hotels brand %q", brand)
		}
		families = append(families, family)
	}
	if opts.Stars < 0 || opts.Stars > 5 {
		return nil, fmt.Errorf("invalid Google Hotels star class")
	}
	var classes []int
	for i := opts.Stars; i > 0 && i <= 5; i++ {
		classes = append(classes, i)
	}
	var cancel, lower, upper, rating any
	if opts.FreeCancellation || opts.RefundableRequired {
		cancel = 1
	}
	if opts.MinPrice > 0 {
		lower = []any{nil, math.Floor(opts.MinPrice)}
	}
	if opts.MaxPrice > 0 {
		upper = []any{nil, math.Ceil(opts.MaxPrice)}
	}
	for _, min := range []int{9, 8, 7} {
		if opts.MinRating >= float64(min) {
			rating = min
			break
		}
	}
	currency := strings.ToUpper(opts.Currency)
	if currency == "" {
		currency = "USD"
	}
	details := []any{googleRPCAmenityIDs(opts), classes, nil, cancel, googleRPCSort(opts), nil, currency, families}
	if opts.EcoCertified {
		details = append(details, nil, 1)
	}
	filters := []any{details, nil, []any{}, []any{lower, upper, 1}}
	if rating != nil || opts.SpecialOffers {
		filters = append(filters, rating)
	}
	if opts.SpecialOffers {
		filters = append(filters, 1)
	}
	params := []any{googleRPCPropertyType(opts.PropertyType), party, window, nil, filters}
	// Request metadata is required for Google to apply the filters.
	return []any{query, params, []any{1, nil, nil, nil, nil, entity, 13, nil, 0}}, nil
}

func googleRPCEncode(payload []any) (string, error) {
	inner, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	// The RPC request tag is "1". Other hotel RPCs use "generic".
	body, err := json.Marshal([][][]any{{{"AtySUc", string(inner), nil, "1"}}})
	if err != nil {
		return "", err
	}
	return strings.ReplaceAll(url.QueryEscape(string(body)), "+", "%20"), nil
}

// Only a successfully decoded list whose schema changed permits a one-page
// fallback. A denial, unexpected HTML body, empty envelope or timeout does not.
var errGoogleRPCShape = fmt.Errorf("%w: no recognizable Google Hotels entries", models.ErrParseFailed)

func googleRPCEntries(ctx context.Context, client *batchexec.Client, query string, opts HotelSearchOptions, entityKey string) ([][]any, error) {
	if err := sources.Require(ctx, "google_hotels"); err != nil {
		return nil, err
	}
	if entityKey != "" && !ValidGoogleEntityKey(entityKey) {
		return nil, fmt.Errorf("invalid Google Hotels entity key")
	}
	if err := googleListRefusal(ctx); err != nil {
		return nil, err
	}
	payload, err := googleRPCPayload(query, opts, entityKey)
	if err != nil {
		return nil, err
	}
	encoded, err := googleRPCEncode(payload)
	if err != nil {
		return nil, err
	}
	// The detail cache tracks acquisition times and explicit refresh requests.
	// A second, opaque response cache would re-date older prices.
	status, body, err := client.PostForm(ctx, batchexec.HotelsURL, "f.req="+encoded)
	if err != nil {
		return nil, googleCallErr("Google Hotels filtered lookup", err)
	}
	if status == http.StatusForbidden {
		return nil, batchexec.ErrBlocked
	}
	if status == http.StatusTooManyRequests {
		HotelRateManager.Record429("google")
	}
	if batchexec.QuotaRefusal(status, body) {
		err := googleCooldownErr(ctx, client, "Google Hotels filtered lookup", status)
		if code, ok := batchexec.WrbStatus(body); ok {
			err = fmt.Errorf("Google Hotels RPC code %d: %w", code, err)
		}
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("Google Hotels filtered lookup returned HTTP %d", status)
	}
	if code, declined := batchexec.WrbStatus(body); declined {
		return nil, fmt.Errorf("Google Hotels (code %d): %w", code, batchexec.ErrDeclined)
	}
	frames, err := batchexec.DecodeBatchResponse(body)
	if err != nil {
		return nil, fmt.Errorf("%w: Google Hotels envelope: %v", models.ErrParseFailed, err)
	}
	raw, err := extractBatchPayload(frames, "AtySUc")
	if err != nil {
		return nil, fmt.Errorf("%w: Google Hotels search payload: %v", models.ErrParseFailed, err)
	}
	if payload, ok := raw.(map[string]any); ok && payload["error"] != nil {
		return nil, fmt.Errorf("Google Hotels returned an error response")
	}
	entries := googleRPCFind(raw)
	if len(entries) == 0 {
		return nil, errGoogleRPCShape
	}
	return entries, nil
}

func googleRPCSearchPage(ctx context.Context, client *batchexec.Client, query string, opts HotelSearchOptions) (parseResult, error) {
	// The public search defaults to lowest price. Bare requests and
	// single-entity lookups use the provider's relevance order instead.
	if opts.Sort == "" && opts.SortOrder == "" {
		opts.Sort = "cheapest"
	}
	entries, err := googleRPCEntries(ctx, client, query, opts, "")
	if err != nil {
		return parseResult{}, err
	}
	rows := make([]models.HotelResult, 0, len(entries))
	seen := map[string]bool{}
	for _, entry := range entries {
		row := googleRPCRow(entry, opts)
		if row.Name == "" || slices.ContainsFunc(row.SourceRefs, func(ref models.SourceRef) bool { return seen[ref.ID] }) {
			continue
		}
		for _, ref := range row.SourceRefs {
			seen[ref.ID] = true
		}
		rows = append(rows, row)
	}
	return parseResult{Hotels: rows}, nil
}
