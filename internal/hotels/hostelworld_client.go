package hotels

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/time/rate"
)

const hostelworldBaseURL = "https://www.hostelworld.com"
const hostelworldAPIBaseURL = "https://prod.apigee.hostelworld.com/legacy-hwapi-service/2.2"

const hostelworldMaxResponseBytes = 16 << 20

var hostelworldLimiter = rate.NewLimiter(rate.Every(time.Second), 1)
var hostelworldAPIKeyPattern = regexp.MustCompile(`APIGEE_KEY:"([^"]+)"`)

type hostelworldPrice struct {
	Value    string `json:"value"`
	Currency string `json:"currency"`
}

type hostelworldProperty struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
	City struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"city"`
	Address1                          string            `json:"address1"`
	Latitude                          float64           `json:"latitude"`
	Longitude                         float64           `json:"longitude"`
	OverallRating                     hostelworldRating `json:"overallRating"`
	LowestAverageDormPricePerNight    *hostelworldPrice `json:"lowestAverageDormPricePerNight"`
	LowestAveragePrivatePricePerNight *hostelworldPrice `json:"lowestAveragePrivatePricePerNight"`
}

type hostelworldRating struct {
	Overall         int `json:"overall"`
	NumberOfRatings int `json:"numberOfRatings"`
}

// Counts may arrive as quoted numbers. Some properties have no rating yet.
func (r *hostelworldRating) UnmarshalJSON(data []byte) error {
	var values struct{ Overall, NumberOfRatings json.Number }
	if err := json.Unmarshal(data, &values); err != nil {
		return err
	}
	r.Overall, _ = strconv.Atoi(values.Overall.String())
	r.NumberOfRatings, _ = strconv.Atoi(values.NumberOfRatings.String())
	return nil
}

type hostelworldPage struct {
	Pagination struct {
		NumberOfPages int `json:"numberOfPages"`
	} `json:"pagination"`
	Properties []hostelworldProperty `json:"properties"`
}

type hostelworldClient struct {
	apiKey string
	http   *http.Client
}

func newHostelworldClient(ctx context.Context) (*hostelworldClient, error) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	client := &hostelworldClient{http: &http.Client{
		Timeout: 20 * time.Second,
		Jar:     jar,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > 0 && (req.URL.Scheme != via[len(via)-1].URL.Scheme || req.URL.Host != via[len(via)-1].URL.Host) {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}}
	status, body, err := client.get(ctx, hostelworldBaseURL, nil)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("hostelworld bootstrap HTTP %d", status)
	}
	match := hostelworldAPIKeyPattern.FindSubmatch(body)
	if len(match) != 2 {
		return nil, errors.New("hostelworld bootstrap API key not found")
	}
	client.apiKey = string(match[1])
	return client, nil
}

func (c *hostelworldClient) get(ctx context.Context, u string, headers map[string]string) (int, []byte, error) {
	if err := hostelworldLimiter.Wait(ctx); err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0, nil, err
	}

	for name, value := range headers {
		req.Header.Set(name, value)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, hostelworldMaxResponseBytes+1))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	if len(body) > hostelworldMaxResponseBytes {
		return resp.StatusCode, nil, errors.New("hostelworld response exceeds size limit")
	}
	return resp.StatusCode, body, nil
}

func (c *hostelworldClient) getJSON(ctx context.Context, u string, target any) error {
	status, body, err := c.get(ctx, u, map[string]string{"api-key": c.apiKey, "Accept": "application/json"})
	if err != nil {
		return err
	}
	if status < 200 || status >= 300 {
		return fmt.Errorf("hostelworld HTTP %d", status)
	}
	return json.Unmarshal(body, target)
}

func (c *hostelworldClient) fetch(ctx context.Context, cityID string, opts HotelSearchOptions) ([]hostelworldProperty, error) {
	return fetchHostelworldWithGet(ctx, cityID, opts, func(ctx context.Context, u string) (int, []byte, error) {
		return c.get(ctx, u, map[string]string{"api-key": c.apiKey, "Accept": "application/json"})
	})
}

func fetchHostelworldWithGet(ctx context.Context, cityID string, opts HotelSearchOptions, get func(context.Context, string) (int, []byte, error)) ([]hostelworldProperty, error) {
	if strings.TrimSpace(cityID) == "" {
		return nil, errors.New("hostelworld city ID is empty")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	pages := 1
	var results []hostelworldProperty
	seen := make(map[int]struct{})
	for page := 1; page <= pages; page++ {
		q := url.Values{
			"page": {strconv.Itoa(page)}, "per-page": {"100"}, "sort": {"price"},
			"currency": {hostelworldCurrency(opts.Currency)}, "guests": {strconv.Itoa(max(opts.Guests, 1))},
		}
		if checkIn, checkOut, ok := stayDates(opts); ok {
			q.Set("date-start", checkIn.Format("2006-01-02"))
			q.Set("num-nights", strconv.Itoa(int(checkOut.Sub(checkIn).Hours()/24)))
		}
		u := hostelworldAPIBaseURL + "/cities/" + url.PathEscape(cityID) + "/properties/?" + q.Encode()
		status, body, err := get(ctx, u)
		if err != nil {
			return hostelworldPartial(results, opts, fmt.Errorf("hostelworld page %d: %w", page, err))
		}

		if status < 200 || status >= 300 {
			return hostelworldPartial(results, opts, fmt.Errorf("hostelworld page %d: HTTP %d", page, status))
		}
		var response hostelworldPage
		if err := json.Unmarshal(body, &response); err != nil {
			return hostelworldPartial(results, opts, fmt.Errorf("hostelworld page %d: decode response: %w", page, err))
		}
		if response.Properties == nil {
			return hostelworldPartial(results, opts, fmt.Errorf("hostelworld page %d missing properties", page))
		}
		newIDs := 0
		for _, property := range response.Properties {
			if property.City.ID != "" && property.City.ID != cityID {
				return hostelworldPartial(results, opts, fmt.Errorf("hostelworld page %d returned city ID %s", page, property.City.ID))
			}
			if _, ok := seen[property.ID]; ok {
				continue
			}
			seen[property.ID] = struct{}{}
			results = append(results, property)
			newIDs++
		}
		if page > 1 && newIDs == 0 {
			opts.markLimited("hostelworld page had no new property IDs")
			break
		}
		if page == 1 {
			pages = max(response.Pagination.NumberOfPages, 1)
			if opts.MaxPages > 0 && pages > opts.MaxPages {
				pages = opts.MaxPages
				opts.markLimited("hostelworld max pages reached")
			}
		}
	}
	return results, nil
}

func hostelworldCurrency(currency string) string {
	if currency == "" {
		return "USD"
	}
	return currency
}

func hostelworldPartial(results []hostelworldProperty, opts HotelSearchOptions, err error) ([]hostelworldProperty, error) {
	if len(results) == 0 {
		return nil, err
	}
	opts.markLimited(err.Error())
	return results, nil
}
