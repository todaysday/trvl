package travelmcp

import (
	"context"
	"errors"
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

func twelveGoFareTerms(o twelveGoOption) (string, string, []string) {
	cabin, unit := models.GroundFareTerms(o.Class.Name)
	if unit != "" {
		return unit, cabin, []string{"Final booking terms require confirmation on 12Go."}
	}
	return "unverified", cabin, []string{"Price basis and final booking terms require confirmation on 12Go."}
}

// Preserve the original public query. The fragment identifies one fare in
// that response and is never transmitted. BookingURL remains the public page.
func twelveGoFareRef(id string, o twelveGoOption, link string, q url.Values) models.SourceRef {
	ref := models.SourceRef{Source: "12go", ID: id, URL: link}
	if id == "" || o.Key == "" || len(q) == 0 {
		return ref
	}
	key := url.Values{"key": {o.Key}, "departure": {o.Departure}, "arrival": {o.Arrival}, "class": {o.Class.Name}}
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
	if !ok || !exactPath || err != nil || keyErr != nil || len(q) != 4 || len(key) != 4 {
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
	var match *twelveGoOption
	for _, t := range trips {
		if t.ID != ref.ID {
			continue
		}
		for _, o := range t.Options {
			if o.Key != key.Get("key") || o.Departure != key.Get("departure") || o.Arrival != key.Get("arrival") || o.Class.Name != key.Get("class") {
				continue
			}
			if match != nil {
				return nil, errors.New("12go returned an ambiguous fare")
			}
			match = &o
		}
	}
	if match == nil {
		return nil, errors.New("12go did not return the exact original fare and times. No alternate trip was used")
	}
	party, _ := strconv.Atoi(q.Get("people"))
	basis, cabin, warnings := twelveGoFareTerms(*match)
	priced := match.Price.Value > 0 && match.Price.Currency != ""
	result := map[string]any{
		"source": "12go", "scope": "exact_fare_recheck", "trip_id": ref.ID, "rate_id": match.Key,
		"departure": match.Departure, "arrival": match.Arrival, "class": match.Class.Name,
		"passengers": party, "source_bookable": match.Bookable, "price_basis": basis,
		"schedule_checked": true, "fare_checked": priced, "availability_checked": match.Seats != nil,
		"ticket_conditions_checked": false, "final_price_verified": false, "warnings": warnings,
		"fetched_at": time.Now().UTC().Format(time.RFC3339),
	}
	if cabin != "" {
		result["cabin"] = cabin
	}
	if priced {
		result["price"] = match.Price.Value
		result["currency"] = match.Price.Currency
	}
	if match.Seats != nil {
		result["seats_left"] = *match.Seats
		result["party_available"] = match.Bookable && *match.Seats >= party
	}
	return result, nil
}
