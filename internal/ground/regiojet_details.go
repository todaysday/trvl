package ground

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
)

// The public website's anonymous /routes/{routeId}/simple read was verified
// against original search IDs. The route/price-class schema is documented in
// https://api.swaggerhub.com/apis/regiojet/affiliate/1.1.0 ; the affiliate
// service's authentication requirements do not apply to this public host.
// Only the website's read endpoint is used, never account or booking APIs.
func regioJetRouteRef(route regiojetSearchResult, currency string) (models.SourceRef, bool) {
	q := url.Values{
		"fromStationId": {strconv.FormatInt(route.DepartureStationID, 10)},
		"toStationId":   {strconv.FormatInt(route.ArrivalStationID, 10)},
		"tariffs":       {"REGULAR"}, "currency": {currency},
	}
	ref := models.SourceRef{
		Source: "regiojet", Namespace: "regiojet_route", Kind: "route", ID: route.ID,
		URL: regiojetBaseURL + "/routes/" + route.ID + "/simple?" + q.Encode(),
	}
	return ref, DetailSupported(ref)
}

func regioJetDetailQuery(ref models.SourceRef) (url.Values, bool) {
	if ref.Namespace != "regiojet_route" || ref.Kind != "route" {
		return nil, false
	}
	// Native route IDs consist of one or more original section IDs. Restrict
	// them to that documented grammar before using them in a constant path.
	for _, section := range strings.Split(ref.ID, ",") {
		if !positiveDecimalID(section) {
			return nil, false
		}
	}
	q, ok := groundDetailQuery(ref.URL, "brn-ybus-pubapi.sa.cz", "/restapi/routes/"+ref.ID+"/simple",
		"fromStationId", "toStationId", "tariffs", "currency")
	if !ok || !positiveDecimalID(q.Get("fromStationId")) || !positiveDecimalID(q.Get("toStationId")) || q.Get("tariffs") != "REGULAR" {
		return nil, false
	}
	return q, q.Get("currency") == "EUR" || q.Get("currency") == "CZK"
}

func regioJetTripDetails(ctx context.Context, ref models.SourceRef) (map[string]any, error) {
	q, ok := regioJetDetailQuery(ref)
	if !ok {
		return nil, fmt.Errorf("regiojet route details require the original route, stations, tariff and currency")
	}
	currency := q.Get("currency")
	// Currency is public source-reference context. The actual documented
	// transport for it is X-Currency, not an undocumented URL parameter.
	q.Del("currency")
	endpoint := regiojetBaseURL + "/routes/" + ref.ID + "/simple?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Currency", currency)
	req.Header.Set("X-Lang", "en")
	resp, err := rateLimitedDo(ctx, regiojetLimiter, req)
	if err != nil {
		return nil, fmt.Errorf("regiojet route details: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("regiojet route details: HTTP %d; no new route search was started", resp.StatusCode)
	}
	const limit = 4 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(body) > limit {
		return nil, fmt.Errorf("regiojet route details exceeded the response limit or could not be read")
	}
	var identity struct {
		ID                 string `json:"id"`
		DepartureStationID int64  `json:"departureStationId"`
		ArrivalStationID   int64  `json:"arrivalStationId"`
		Currency           string `json:"currency"`
	}
	var route map[string]any
	if json.Unmarshal(body, &identity) != nil || json.Unmarshal(body, &route) != nil {
		return nil, fmt.Errorf("regiojet route details: invalid JSON")
	}
	if identity.ID != ref.ID || strconv.FormatInt(identity.DepartureStationID, 10) != q.Get("fromStationId") || strconv.FormatInt(identity.ArrivalStationID, 10) != q.Get("toStationId") {
		return nil, fmt.Errorf("regiojet route details did not identify the requested route and station segment")
	}
	if identity.Currency != "" && strings.ToUpper(identity.Currency) != currency {
		return nil, fmt.Errorf("regiojet route details returned a different currency")
	}
	fare, availability, conditions := positiveRegioJetPrice(route["priceFrom"]), regioJetAvailability(route), false
	classes, _ := route["priceClasses"].([]any)
	for _, value := range classes {
		class, _ := value.(map[string]any)
		tariffs, _ := class["tariffs"].([]any)
		if len(tariffs) > 0 && (len(tariffs) != 1 || tariffs[0] != "REGULAR") {
			return nil, fmt.Errorf("regiojet route details returned a different passenger tariff")
		}
		if len(tariffs) == 1 {
			price, present := class["price"].(float64)
			fare = fare || present && price >= 0
		}
		availability = availability || regioJetAvailability(class)
		terms, _ := class["conditions"].(map[string]any)
		conditions = conditions || len(terms) > 0
	}
	departure, _ := route["departureTime"].(string)
	arrival, _ := route["arrivalTime"].(string)
	_, depErr := time.Parse(time.RFC3339, departure)
	_, arrErr := time.Parse(time.RFC3339, arrival)
	return map[string]any{
		"source": ref.Source, "route_id": ref.ID, "scope": "route_segment", "route": route,
		"currency": currency, "currency_basis": "provider X-Currency response selection",
		"pricing_party":    map[string]any{"adults": 1, "children": 0, "tariffs": []string{"REGULAR"}},
		"schedule_checked": depErr == nil && arrErr == nil,
		"fare_checked":     fare, "availability_checked": availability, "ticket_conditions_checked": conditions,
		"quote_total_verified": false,
		"fetched_at":           time.Now().UTC().Format(time.RFC3339),
		"notice":               "Fresh data for the original route and station segment, for one REGULAR adult. Class prices, free-seat counts and ticket terms are preserved when supplied. Credit-account prices are separate from ordinary prices; any mandatory surcharge is separate from the published base/class fare. This does not verify a final checkout total or a different passenger party, and does not reserve a seat.",
	}, nil
}

func positiveRegioJetPrice(value any) bool {
	price, ok := value.(float64)
	return ok && price > 0
}

func regioJetAvailability(route map[string]any) bool {
	if _, ok := route["bookable"].(bool); ok {
		return true
	}
	seats, ok := route["freeSeatsCount"].(float64)
	return ok && seats >= 0 && math.Trunc(seats) == seats
}
