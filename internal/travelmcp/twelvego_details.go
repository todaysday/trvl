package travelmcp

import (
	"context"
	"errors"
	"math"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
)

const twelveGoSearchPath = "/api/nuxt/en/tripsV2/search"

func (c twelveGoClient) trips(ctx context.Context, values url.Values) ([]twelveGoTrip, error) {
	var response struct {
		Trips []twelveGoTrip `json:"trips"`
	}
	if err := c.get(ctx, twelveGoSearchPath, values, &response); err != nil {
		return nil, err
	}
	if response.Trips == nil {
		return nil, errors.New("12go response missing trips")
	}
	return response.Trips, nil
}

func twelveGoFareTerms(t twelveGoTrip, o twelveGoOption) (string, string, []string) {
	cabin, unit := models.GroundFareTerms(o.Class.Name)
	// The ticket feed carries the unit on each option, not just the trip.
	// For scheduled seats the site displays these as "per adult" even
	// when people=2. Multi-pax alone does not say how many units to buy.
	if unit == "" && o.MultiPax != nil && !*o.MultiPax && len(t.Modes) == 1 {
		switch transportMode(t.Modes[0]) {
		case "ferry", "bus", "train":
			unit = "per_person"
		}
	}
	if unit != "" {
		return unit, cabin, []string{"Final booking terms require confirmation on 12Go."}
	}
	return "unverified", cabin, []string{"Price basis and final booking terms require confirmation on 12Go."}
}

// Preserve the original public query. The fragment identifies one fare in
// that response and is never transmitted. BookingURL remains the public page.
func twelveGoFareRef(t twelveGoTrip, o twelveGoOption, link string, q url.Values) models.SourceRef {
	ref := models.SourceRef{Source: "12go", ID: t.ID, URL: link}
	if t.ID == "" || o.Key == "" || len(q) == 0 {
		return ref
	}
	key := url.Values{"key": {o.Key}, "departure": {o.Departure}, "arrival": {o.Arrival}, "class": {o.Class.Name}}
	if route := twelveGoRouteIdentity(t, o); route != "" {
		key.Set("route", route)
	}
	ref.URL = "https://12go.asia" + twelveGoSearchPath + "?" + q.Encode() + "#" + key.Encode()
	ref.Namespace, ref.Kind = "12go_trip", "rate"
	return ref
}

func twelveGoDetailQuery(ref models.SourceRef) (url.Values, url.Values, bool) {
	if ref.Source != "12go" || ref.Namespace != "12go_trip" || ref.Kind != "rate" ||
		ref.ID == "" || len(ref.URL) > 8192 {
		return nil, nil, false
	}
	raw, fragment, ok := strings.Cut(ref.URL, "#")
	raw, exactPath := strings.CutPrefix(raw, "https://12go.asia"+twelveGoSearchPath+"?")
	q, err := url.ParseQuery(raw)
	key, keyErr := url.ParseQuery(fragment)
	if !ok || !exactPath || err != nil || keyErr != nil || len(q) != 4 {
		return nil, nil, false
	}
	if key.Has("route") {
		if len(key) != 5 || len(key["route"]) != 1 || !twelveGoRoutePattern.MatchString(key.Get("route")) {
			return nil, nil, false
		}
	} else if len(key) != 4 {
		return nil, nil, false
	}
	for _, k := range []string{"fromId", "toId", "date", "people"} {
		if len(q[k]) != 1 || q.Get(k) == "" || len(q.Get(k)) > 128 || strings.IndexFunc(q.Get(k), func(r rune) bool { return r <= ' ' || r == 127 }) >= 0 {
			return nil, nil, false
		}
	}
	for _, k := range []string{"key", "departure", "arrival", "class"} {
		if len(key[k]) != 1 || k != "class" && key.Get(k) == "" {
			return nil, nil, false
		}
	}
	n, err := strconv.Atoi(q.Get("people"))
	validStamp := func(stamp string) bool {
		_, err := time.Parse(time.DateTime, stamp)
		if err != nil {
			_, err = time.Parse("2006-01-02 15:04", stamp)
		}
		return err == nil
	}
	if err != nil || n < 1 || strconv.Itoa(n) != q.Get("people") || !validStamp(key.Get("departure")) || !validStamp(key.Get("arrival")) || !strings.HasPrefix(key.Get("departure"), q.Get("date")+" ") {
		return nil, nil, false
	}
	return q, key, true
}

func TwelveGoDetailSupported(ref models.SourceRef) bool {
	_, _, ok := twelveGoDetailQuery(ref)
	return ok
}

type twelveGoRecheckKey struct{}

// WithTwelveGoRechecks confines reuse to a single get_details call. Cabins
// and seats from the same dated request use the same fresh response.
func WithTwelveGoRechecks(ctx context.Context) context.Context {
	return context.WithValue(ctx, twelveGoRecheckKey{}, new(sync.Map))
}

func TwelveGoDetails(ctx context.Context, ref models.SourceRef) (map[string]any, error) {
	if _, err := sourceConfig("12go"); err != nil {
		return nil, err
	}
	return newTwelveGoClient().recheck(ctx, ref)
}

func (c twelveGoClient) recheck(ctx context.Context, ref models.SourceRef) (map[string]any, error) {
	q, key, ok := twelveGoDetailQuery(ref)
	if !ok {
		return nil, errors.New("12go requires the original complete fare reference")
	}
	fetch := func() ([]twelveGoTrip, error) { return c.trips(ctx, q) }
	if cache, _ := ctx.Value(twelveGoRecheckKey{}).(*sync.Map); cache != nil {
		get, _ := cache.LoadOrStore(q.Encode(), sync.OnceValues(fetch))
		fetch = get.(func() ([]twelveGoTrip, error))
	}
	trips, err := fetch()
	if err != nil {
		return nil, err
	}
	trip, match, err := matchTwelveGoFare(trips, ref.ID, key)
	if err != nil {
		return nil, err
	}
	party, _ := strconv.Atoi(q.Get("people"))
	basis, cabin, warnings := twelveGoFareTerms(*trip, *match)
	priced := match.Price.Value > 0 && match.Price.Currency != ""
	result := map[string]any{
		"source": "12go", "scope": "exact_fare_recheck", "trip_id": trip.ID, "rate_id": match.Key,
		"departure": match.Departure, "arrival": match.Arrival, "class": match.Class.Name,
		"passengers": party, "source_bookable": match.Bookable, "price_basis": basis,
		"schedule_checked": true, "fare_checked": priced, "availability_checked": match.Seats != nil,
		"ticket_conditions_checked": false, "final_price_verified": false, "warnings": warnings,
		"fetched_at": time.Now().UTC().Format(time.RFC3339),
	}
	if trip.ID != ref.ID {
		result["original_trip_id"] = ref.ID
		result["match_method"] = "same_option_stops_operator_class_and_times"
	}
	if cabin != "" {
		result["cabin"] = cabin
	}
	if priced {
		result["price"] = match.Price.Value
		result["currency"] = match.Price.Currency
		quote := models.PriceSource{PriceBasis: basis, Passengers: &party, Cabin: cabin}
		if size := quote.GroundUnitSize(); size > 0 && match.Bookable && (match.Seats == nil || *match.Seats >= party) {
			total := match.Price.Value * float64(party) / float64(size)
			result["party_fare"] = math.Round(total*100) / 100
		}
	}
	if match.Seats != nil {
		result["seats_left"] = *match.Seats
		result["party_available"] = match.Bookable && *match.Seats >= party
	}
	return result, nil
}
