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
	Price     twelveGoMoney `json:"price"`
	Bookable  bool          `json:"is_bookable"`
	Departure string        `json:"dep_time"`
	Arrival   string        `json:"arr_time"`
	Seats     *int          `json:"available_seats"`
	Class     struct {
		Name string `json:"name"`
	} `json:"class"`
}
type twelveGoTrip struct {
	ID        string `json:"id"`
	Duration  int    `json:"duration"`
	From, To  twelveGoStop
	Modes     []string `json:"vehclasses"`
	Operators []struct {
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
func (c twelveGoClient) place(ctx context.Context, query string) (twelveGoPlace, error) {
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
	var response struct {
		Trips []twelveGoTrip `json:"trips"`
	}
	if err = c.get(ctx, "/api/nuxt/en/tripsV2/search", values, &response); err != nil {
		return nil, err
	}
	if response.Trips == nil {
		return nil, errors.New("12go response missing trips")
	}
	link := "https://12go.asia/en/travel/" + from.Slug + "/" + to.Slug + "?" + url.Values{"date": {req.Date}, "people": {fmt.Sprint(req.Adults)}}.Encode()
	return mapTwelveGo(response.Trips, req, link), nil
}
func mapTwelveGo(trips []twelveGoTrip, req GroundRequest, link string) []models.GroundRoute {
	var routes []models.GroundRoute
	for _, t := range trips {
		mode := "mixed"
		if len(t.Modes) == 1 {
			mode = t.Modes[0]
			if mode == "avia" {
				continue
			}
		}
		operator := "12go"
		if len(t.Operators) > 0 && t.Operators[0].Name != "" {
			operator = t.Operators[0].Name
		}
		for _, o := range t.Options {
			if !o.Bookable || !strings.HasPrefix(o.Departure, req.Date+" ") || o.Arrival == "" || o.Price.Value <= 0 || o.Price.Currency == "" {
				continue
			}
			if req.Type != "" && req.Type != "all" && req.Type != mode {
				continue
			}
			dep := models.GroundStop{ID: fmt.Sprint(t.From.ID), IDNamespace: "12go", City: req.From, Station: t.From.FullName, Time: strings.Replace(o.Departure, " ", "T", 1)}
			arr := models.GroundStop{ID: fmt.Sprint(t.To.ID), IDNamespace: "12go", City: req.To, Station: t.To.FullName, Time: strings.Replace(o.Arrival, " ", "T", 1)}
			ref := models.SourceRef{Source: "12go", ID: t.ID, URL: link}
			price := models.PriceSource{Provider: "12go", Seller: operator, Price: o.Price.Value, Currency: o.Price.Currency, Provenance: models.PriceLive, PriceBasis: "unverified", PriceConfidence: "unverified", BookingURL: link, Class: o.Class.Name, SeatsLeft: o.Seats, SourceRefs: []models.SourceRef{ref}, Warnings: []string{"Price basis and final booking terms require confirmation on 12Go."}}
			routes = append(routes, models.GroundRoute{Provider: "12go", Type: mode, Price: o.Price.Value, Currency: o.Price.Currency, PriceProvenance: models.PriceLive, Duration: t.Duration, Departure: dep, Arrival: arr, TransfersUnknown: true, BookingURL: link, SourceRefs: []models.SourceRef{ref}, Sources: []models.PriceSource{price}, SeatsLeft: o.Seats})
		}
	}
	return routes
}
