package travelmcp

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

// StoredFlightPrice is an observation, not an available flight or a quote for
// the requested party. PriceWin's calendar publishes one-way prices per adult.
type StoredFlightPrice struct {
	Date           string  `json:"date"`
	Price          float64 `json:"price"`
	Currency       string  `json:"currency"`
	Source         string  `json:"source"`
	ObservedSource string  `json:"observed_source,omitempty"`
	ObservedAt     string  `json:"observed_at,omitempty"`
	RetrievedAt    string  `json:"retrieved_at,omitempty"`
	Cabin          string  `json:"cabin"`
	PriceBasis     string  `json:"price_basis"`
	DataKind       string  `json:"data_kind"`
}

type FlightCalendarRequest struct {
	Origin, Destination, FromDate, ToDate, Cabin string
}

const storedFlightNotice = "Stored one-way observations for one adult, not live fares, availability checks or predictions. Missing observations mean insufficient stored data. Search the selected date to obtain current prices for the actual party."

func flightHistoryRequest(origin, destination, cabin string) (map[string]any, error) {
	validAirport := func(s string) bool {
		return len(s) == 3 && strings.IndexFunc(s, func(r rune) bool { return r < 'A' || r > 'Z' }) < 0
	}
	if !validAirport(origin) || !validAirport(destination) {
		return nil, fmt.Errorf("flight history requires one origin and one destination IATA code")
	}
	if cabin == "" {
		cabin = "economy"
	}
	if !slices.Contains([]string{"economy", "premium_economy", "business", "first"}, cabin) {
		return nil, fmt.Errorf("unsupported flight history cabin %q", cabin)
	}
	return map[string]any{"origin": origin, "destination": destination, "cabin": cabin}, nil
}

// PriceWinFareCalendar reads each requested calendar month once in one MCP
// session. It never starts a search when a day has no stored observation.
func PriceWinFareCalendar(ctx context.Context, req FlightCalendarRequest) ([]StoredFlightPrice, models.ProviderStatus) {
	const source = "pricewin"
	failed := func(err error) ([]StoredFlightPrice, models.ProviderStatus) {
		return nil, providerStatus(source, 0, err)
	}
	if err := sources.Require(ctx, source); err != nil {
		return failed(err)
	}
	args, err := flightHistoryRequest(req.Origin, req.Destination, req.Cabin)
	if err != nil {
		return failed(err)
	}
	from, err := time.Parse("2006-01-02", req.FromDate)
	if err != nil {
		return failed(fmt.Errorf("invalid calendar start date"))
	}
	to, err := time.Parse("2006-01-02", req.ToDate)
	if err != nil || to.Before(from) {
		return failed(fmt.Errorf("invalid calendar end date"))
	}
	firstMonth := time.Date(from.Year(), from.Month(), 1, 0, 0, 0, 0, time.UTC)
	lastMonth := time.Date(to.Year(), to.Month(), 1, 0, 0, 0, 0, time.UTC)
	if lastMonth.After(firstMonth.AddDate(0, 5, 0)) {
		return failed(fmt.Errorf("PriceWin history is limited to six calendar months per request"))
	}
	ctx, client, close, err := connect(ctx, source)
	if err != nil {
		return failed(err)
	}
	defer close()
	var rows []StoredFlightPrice
	for month := firstMonth; !month.After(lastMonth); month = month.AddDate(0, 1, 0) {
		args["month"] = month.Format("2006-01")
		response, callErr := client.Call(ctx, "get_flight_fare_calendar", args)
		if callErr != nil {
			return rows, providerStatus(source, len(rows), callErr)
		}
		body, parseErr := payload(response)
		if parseErr != nil {
			return rows, providerStatus(source, len(rows), parseErr)
		}
		page, parseErr := priceWinCalendarRows(body, req, args["month"].(string), args["cabin"].(string))
		rows = append(rows, page...)
		if parseErr != nil {
			return rows, providerStatus(source, len(rows), parseErr)
		}
	}
	slices.SortFunc(rows, func(a, b StoredFlightPrice) int { return strings.Compare(a.Date, b.Date) })
	return rows, providerStatus(source, len(rows), nil)
}

func priceWinCalendarRows(body map[string]any, req FlightCalendarRequest, month, cabin string) ([]StoredFlightPrice, error) {
	for key, want := range map[string]string{"origin": req.Origin, "destination": req.Destination, "month": month, "cabin": cabin} {
		if got := text(body, key); got != want {
			return nil, fmt.Errorf("PriceWin calendar returned a different or missing %s", key)
		}
	}
	days, err := requireArray(body, "days")
	if err != nil {
		return nil, err
	}
	currency := strings.ToUpper(text(body, "currency"))
	seen := map[string]bool{}
	var result []StoredFlightPrice
	for _, value := range days {
		day := object(value)
		date := text(day, "date")
		if _, err := time.Parse("2006-01-02", date); err != nil || !strings.HasPrefix(date, month+"-") || seen[date] {
			return result, fmt.Errorf("PriceWin calendar contains an invalid or repeated date")
		}
		seen[date] = true
		if date < req.FromDate || date > req.ToDate || day["price"] == nil {
			continue
		}
		price := number(day["price"])
		if price <= 0 || len(currency) != 3 {
			return result, fmt.Errorf("PriceWin calendar contains an invalid priced observation")
		}
		result = append(result, StoredFlightPrice{
			Date: date, Price: price, Currency: currency, Source: "pricewin",
			ObservedSource: text(day, "source"), ObservedAt: text(day, "observedAt"), RetrievedAt: text(body, "retrievedAt"),
			Cabin: cabin, PriceBasis: "one_way_per_adult", DataKind: "stored_observation",
		})
	}
	return result, nil
}

// PriceWinFlightInsight preserves the source's historical assessment, including
// a null insight. Missing history never becomes a current price or prediction.
func PriceWinFlightInsight(ctx context.Context, origin, destination, date, cabin string) (map[string]any, error) {
	if err := sources.Require(ctx, "pricewin"); err != nil {
		return nil, err
	}
	args, err := flightHistoryRequest(origin, destination, cabin)
	if err != nil {
		return nil, err
	}
	if _, err := time.Parse("2006-01-02", date); err != nil {
		return nil, fmt.Errorf("departure_date must be YYYY-MM-DD")
	}
	args["date"] = date
	ctx, client, close, err := connect(ctx, "pricewin")
	if err != nil {
		return nil, err
	}
	defer close()
	response, err := client.Call(ctx, "get_flight_price_insight", args)
	if err != nil {
		return nil, err
	}
	body, err := payload(response)
	if err != nil {
		return nil, err
	}
	insight, exists := body["insight"]
	if !exists {
		return nil, fmt.Errorf("PriceWin response omitted the insight field")
	}
	if insight != nil {
		if _, ok := insight.(map[string]any); !ok {
			return nil, fmt.Errorf("PriceWin insight must be an object or null")
		}
	}
	return map[string]any{
		"source": "pricewin", "origin": origin, "destination": destination, "departure_date": date, "cabin": args["cabin"],
		"data_kind": "stored_observation", "price_basis": "one_way_per_adult", "live_price_verified": false,
		"insight": insight, "source_result": body, "notice": storedFlightNotice,
	}, nil
}
