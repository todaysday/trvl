package travelmcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
)

var twelveGoSlug = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

type twelveGoPlace struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	NameEN string `json:"name_en"`
	Slug   string `json:"slug"`
}
type twelveGoMoney struct {
	Value    float64 `json:"value"`
	Currency string  `json:"fxcode"`
}
type twelveGoStop struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	FullName string `json:"name_full"`
}
type twelveGoOption struct {
	Key       string        `json:"trip_key"`
	MultiPax  *bool         `json:"is_multi_pax"`
	Price     twelveGoMoney `json:"price"`
	Bookable  bool          `json:"is_bookable"`
	Departure string        `json:"dep_time"`
	Arrival   string        `json:"arr_time"`
	Seats     *int          `json:"available_seats"`
	Class     struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	} `json:"class"`
}
type twelveGoTrip struct {
	ID        string `json:"id"`
	Duration  int    `json:"duration"`
	From, To  twelveGoStop
	Modes     []string `json:"vehclasses"`
	Operators []struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	} `json:"operators"`
	Options []twelveGoOption `json:"travel_options"`
}

type twelveGoClient struct {
	base string
	http *http.Client
}

func newTwelveGoClient() twelveGoClient {
	return twelveGoClient{base: "https://12go.asia", http: &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}
func (c twelveGoClient) get(ctx context.Context, path string, query url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path+"?"+query.Encode(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Mozilla/5.0")
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("12go request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("12go returned HTTP %d", resp.StatusCode)
	}
	dec := json.NewDecoder(io.LimitReader(resp.Body, 8<<20))
	if err = dec.Decode(out); err != nil {
		return errors.New("12go returned invalid or incomplete JSON")
	}
	return nil
}

type twelveGoLocationsKey struct{}

// WithTwelveGoLocations confines place lookup reuse to this request.
func WithTwelveGoLocations(ctx context.Context) context.Context {
	if ctx.Value(twelveGoLocationsKey{}) != nil {
		return ctx
	}
	return context.WithValue(ctx, twelveGoLocationsKey{}, new(sync.Map))
}

func (c twelveGoClient) place(ctx context.Context, query string) (twelveGoPlace, error) {
	query = strings.TrimSpace(query)
	cache, _ := ctx.Value(twelveGoLocationsKey{}).(*sync.Map)
	if cache == nil {
		return c.fetchPlace(ctx, query)
	}
	key := [2]string{c.base, strings.ToLower(query)}
	get, _ := cache.LoadOrStore(key, sync.OnceValues(func() (twelveGoPlace, error) { return c.fetchPlace(ctx, query) }))
	place, err := get.(func() (twelveGoPlace, error))()
	if err != nil {
		cache.Delete(key)
	}
	return place, err
}

func (c twelveGoClient) fetchPlace(ctx context.Context, query string) (twelveGoPlace, error) {
	var rows []twelveGoPlace
	if err := c.get(ctx, "/api/nuxt/en/typeahead/fetch", url.Values{"query": {query}}, &rows); err != nil {
		return twelveGoPlace{}, err
	}
	var matches []twelveGoPlace
	for _, p := range rows {
		if p.ID != "" && twelveGoSlug.MatchString(p.Slug) && (strings.EqualFold(query, p.Name) || strings.EqualFold(query, p.NameEN) || strings.EqualFold(query, p.Slug)) {
			matches = append(matches, p)
		}
	}
	if len(matches) != 1 {
		return twelveGoPlace{}, fmt.Errorf("12go location %q is unresolved or ambiguous", query)
	}
	return matches[0], nil
}
func (c twelveGoClient) search(ctx context.Context, req GroundRequest) ([]models.GroundRoute, error) {
	if _, err := time.Parse("2006-01-02", req.Date); err != nil {
		return nil, errors.New("12go requires a YYYY-MM-DD date")
	}
	from, err := c.place(ctx, req.From)
	if err != nil {
		return nil, err
	}
	to, err := c.place(ctx, req.To)
	if err != nil {
		return nil, err
	}
	values := url.Values{"fromId": {from.ID}, "toId": {to.ID}, "date": {req.Date}, "people": {fmt.Sprint(req.Adults)}}
	trips, err := c.trips(ctx, values)
	if err != nil {
		return nil, err
	}
	link := "https://12go.asia/en/travel/" + from.Slug + "/" + to.Slug + "?" + url.Values{"date": {req.Date}, "people": {fmt.Sprint(req.Adults)}}.Encode()
	return mapTwelveGoWithQuery(trips, req, link, values), nil
}
func mapTwelveGo(trips []twelveGoTrip, req GroundRequest, link string) []models.GroundRoute {
	return mapTwelveGoWithQuery(trips, req, link, nil)
}

func mapTwelveGoWithQuery(trips []twelveGoTrip, req GroundRequest, link string, query url.Values) []models.GroundRoute {
	var routes []models.GroundRoute
	for _, t := range trips {
		mode := groundMode(distinctModes(t.Modes))
		if mode == "" || (req.Type != "" && req.Type != "all" && req.Type != mode) {
			continue
		}
		// A mode summary can establish a mixed trip but cannot supply
		// stations, timestamps, connections or a through-ticket guarantee.
		var legs []models.GroundLeg
		var carriers []string
		for _, op := range t.Operators {
			if name := strings.TrimSpace(op.Name); name != "" {
				carriers = append(carriers, name)
			}
		}
		for i, raw := range t.Modes {
			if transportMode(raw) == "" {
				continue
			}
			leg := models.GroundLeg{Type: transportMode(raw)}
			if len(t.Modes) == len(t.Operators) {
				leg.Provider = t.Operators[i].Name
			}
			legs = append(legs, leg)
		}
		operator := strings.Join(carriers, " + ")
		// The native API groups fare options under one trip. Preserve that
		// grouping only when their actual departure and arrival also agree.
		times := make(map[[2]string]int)
		for _, o := range t.Options {
			if !o.Bookable || !strings.HasPrefix(o.Departure, req.Date+" ") || o.Arrival == "" || o.Price.Value <= 0 || o.Price.Currency == "" {
				continue
			}
			if o.Seats != nil && *o.Seats < max(1, req.Adults) {
				continue
			}
			dep := twelveGoGroundStop(t.From, req.From, o.Departure)
			arr := twelveGoGroundStop(t.To, req.To, o.Arrival)
			ref := twelveGoFareRef(t, o, link, query)
			basis, cabin, warnings := twelveGoFareTerms(t, o)
			price := models.PriceSource{
				Provider: "12go", Seller: operator, Passengers: ptr(max(1, req.Adults)), RateID: o.Key,
				GroundLegs: legs, Price: o.Price.Value, Currency: o.Price.Currency, Provenance: models.PriceLive,
				PriceBasis: basis, Cabin: cabin, PriceConfidence: "unverified", BookingURL: link,
				Class: o.Class.Name, SeatsLeft: o.Seats, SourceRefs: []models.SourceRef{ref},
				RetrievedAt: time.Now().UTC(), Freshness: models.FreshnessLive,
				Warnings: append(warnings, "provider_summary_without_segments"),
			}
			key := [2]string{dep.Time, arr.Time}
			if at, ok := times[key]; ok {
				routes[at].Sources = append(routes[at].Sources, price)
				routes[at].SourceRefs = models.MergeSourceRefs(routes[at].SourceRefs, price.SourceRefs)
				// The seat count is specific to each fare.
				routes[at].SeatsLeft = nil
				continue
			}
			times[key] = len(routes)
			routes = append(routes, models.GroundRoute{
				Provider: "12go", Type: mode, Price: o.Price.Value, Currency: o.Price.Currency, PriceProvenance: models.PriceLive,
				Duration: t.Duration, Departure: dep, Arrival: arr, TransfersUnknown: true, Legs: legs, BookingURL: link,
				SourceRefs: []models.SourceRef{ref}, Sources: []models.PriceSource{price}, SeatsLeft: o.Seats,
			})
		}
	}
	return routes
}

func twelveGoGroundStop(stop twelveGoStop, city, stamp string) models.GroundStop {
	s := models.GroundStop{City: city, Station: stop.FullName, Time: strings.Replace(stamp, " ", "T", 1)}
	if s.Station == "" {
		s.Station = stop.Name
	}
	if stop.ID > 0 {
		s.ID, s.IDNamespace = fmt.Sprint(stop.ID), "12go"
	}
	return s
}
