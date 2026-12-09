package travelmcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/MikkoParkkola/trvl/internal/mcpbridge"
	"github.com/MikkoParkkola/trvl/internal/models"
)

func searchGo2Trip(ctx context.Context, c *mcpbridge.Client, req FlightRequest) ([]models.FlightResult, error) {
	cabin := map[string]string{"economy": "tour", "premium_economy": "tourPlus", "business": "business", "first": "first"}[req.CabinClass]
	if cabin == "" {
		return nil, fmt.Errorf("%w: unknown cabin class", ErrUnsupported)
	}
	args := map[string]any{"origin": req.Origin, "destination": req.Destination, "departure_date": req.Date, "adults": req.Adults, "flight_class": cabin, "language": "en", "market": "uk"}
	if req.ReturnDate != "" {
		args["return_date"] = req.ReturnDate
	}
	// The live schema has market, not currency. Preserve the currency returned
	// by the selected market rather than labelling it as the requested one.
	r, err := c.Call(ctx, "search_flights", args)
	if err != nil {
		return nil, err
	}
	m, err := payload(r)
	if err != nil {
		return nil, err
	}
	rows, err := requireArray(m, "flights")
	if err != nil {
		return nil, err
	}
	var flights []models.FlightResult
	for _, v := range rows {
		row := object(v)
		f := models.FlightResult{Provider: "go2trip", BookingURL: link(row["deep_link"])}
		outbound, inbound := object(row["outbound"]), object(row["inbound"])
		f.Legs = go2TripLegs(outbound, "")
		if !completeDirection(f.Legs, req.Date) {
			continue
		}
		if req.ReturnDate != "" {
			returnLegs := go2TripLegs(inbound, "inbound")
			if !completeDirection(returnLegs, req.ReturnDate) {
				continue
			}
			f.FareType = models.FareRoundTrip
			for i := range f.Legs {
				f.Legs[i].Direction = "outbound"
			}
			f.Legs = append(f.Legs, returnLegs...)
		} else if len(array(inbound["flights"])) > 0 {
			continue
		}
		if len(f.Legs) == 0 {
			continue
		}
		f.Duration = int(number(outbound["duration_minutes"]) + number(inbound["duration_minutes"]))
		f.Stops = max(0, len(array(outbound["flights"]))-1) + max(0, len(array(inbound["flights"]))-1)
		q := quote("go2trip", "Go2Trip", text(row, "id"), f.BookingURL, number(row["price"]), text(row, "currency"), "group_total")
		q.Passengers = ptr(req.Adults)
		q.Cabin = req.CabinClass
		q.FareType = f.FareType
		q.FlightLegs = append([]models.FlightLeg(nil), f.Legs...)
		for _, detail := range array(row["pricing_details"]) {
			breakdown := object(detail)
			if passengerType := text(breakdown, "passenger_type"); passengerType != "" {
				q.PassengerPrices = append(q.PassengerPrices, models.PassengerPrice{PassengerType: passengerType, TotalPrice: number(breakdown["total_price"]), Currency: q.Currency})
			}
		}
		q.SeatsLeft = optionalInt(row["seats_remaining"])
		f.Sources = []models.PriceSource{q}
		f.SourceRefs = q.SourceRefs
		f.Price = q.Price / float64(req.Adults)
		f.Currency = q.Currency
		if q.Price <= 0 || q.Currency == "" {
			f.Price = 0
			f.PriceProvenance = models.PriceUnavailable
		}
		if req.Currency != f.Currency && f.Currency != "" {
			f.Warnings = append(f.Warnings, "source_market_currency_differs_from_request")
		}
		flights = append(flights, f)
	}
	err = checkArrayParse(len(rows), len(flights))
	if err == nil && int(number(m["total"])) > len(rows) {
		err = errors.New("Go2Trip returns a curated subset, not every matching fare")
	}
	return flights, err
}

func completeDirection(legs []models.FlightLeg, requestedDate string) bool {
	if len(legs) == 0 {
		return false
	}
	for _, leg := range legs {
		if leg.DepartureAirport.Code == "" || leg.ArrivalAirport.Code == "" || len(leg.DepartureTime) < 10 || len(leg.ArrivalTime) < 10 {
			return false
		}
	}
	return requestedDate == "" || strings.HasPrefix(legs[0].DepartureTime, requestedDate+"T")
}

func go2TripLegs(direction map[string]any, label string) []models.FlightLeg {
	var legs []models.FlightLeg
	for _, v := range array(direction["flights"]) {
		r := object(v)
		l := models.FlightLeg{DepartureAirport: models.AirportInfo{Code: text(r, "from")}, ArrivalAirport: models.AirportInfo{Code: text(r, "to")},
			DepartureTime: text(r, "departure_local"), ArrivalTime: text(r, "arrival_local"), FlightNumber: text(r, "flight_number"), Duration: int(number(r["duration_minutes"])), Direction: label,
			Cabin: text(r, "cabin"), FareBrand: text(r, "brand"), CheckedBagIncluded: boolean(r["checked_bag_included"]), DepartureTerminal: text(r, "terminal_from"), ArrivalTerminal: text(r, "terminal_to")}
		l.SeatsRemaining = optionalInt(r["seats_remaining"])
		legs = append(legs, l)
	}
	return legs
}

type requestCacheKey struct{}
type cachedPayload struct {
	done chan struct{}
	rows []any
	err  error
}
type requestCache struct {
	mu      sync.Mutex
	entries map[string]*cachedPayload
}

// WithRequestCache shares a single logical Virail query between modes within
// one composed request. It is neither a global cache nor shared across users.
func WithRequestCache(ctx context.Context) context.Context {
	if _, ok := ctx.Value(requestCacheKey{}).(*requestCache); ok {
		return ctx
	}
	return context.WithValue(ctx, requestCacheKey{}, &requestCache{entries: map[string]*cachedPayload{}})
}

func virailTrips(ctx context.Context, req GroundRequest) ([]any, error) {
	if req.ReturnDate != "" {
		return nil, fmt.Errorf("%w: Virail only supports one date per query", ErrUnsupported)
	}
	args := map[string]any{"departure": req.From, "arrival": req.To, "date": req.Date, "adults": req.Adults, "currency": req.Currency, "locale": "en", "tld": "com"}
	run := func() ([]any, error) {
		ctx, c, close, err := connect(ctx, "virail")
		if err != nil {
			return nil, err
		}
		defer close()
		r, err := c.Call(ctx, "search_transport", args)
		if err != nil {
			return nil, err
		}
		if len(r.Data) == 0 && strings.HasPrefix(r.Text, "No connections found from ") {
			return nil, errors.New("Virail omitted structured completion status for an empty response; availability is unknown")
		}
		m, err := payload(r)
		if err != nil {
			if rows, parseErr := requireArray(m, "trips"); parseErr == nil {
				return rows, err
			}
			return nil, err
		}
		rows, err := requireArray(m, "trips")
		if err != nil {
			return nil, err
		}
		if text(m, "status") != "success" {
			return rows, errors.New("Virail search is partial or has unknown completion")
		}
		return rows, nil
	}
	cache, _ := ctx.Value(requestCacheKey{}).(*requestCache)
	if cache == nil {
		return run()
	}
	keyBytes, _ := json.Marshal(args)
	key := string(keyBytes)
	cache.mu.Lock()
	entry, exists := cache.entries[key]
	if !exists {
		entry = &cachedPayload{done: make(chan struct{})}
		cache.entries[key] = entry
	}
	cache.mu.Unlock()
	if exists {
		select {
		case <-entry.done:
			return entry.rows, entry.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	entry.rows, entry.err = run()
	close(entry.done)
	return entry.rows, entry.err
}

func modes(m map[string]any) []string {
	var values []string
	for _, v := range stringsList(m["transport"]) {
		switch strings.ToLower(v) {
		case "plane", "airplane", "flight", "flights":
			v = "flight"
		case "bus", "coach":
			v = "bus"
		case "train", "rail":
			v = "train"
		case "boat", "ferry":
			v = "ferry"
		case "carpool", "rideshare", "carsharing":
			v = "carpool"
		}
		values = append(values, v)
	}
	return values
}

func mapVirailGround(rows []any, req GroundRequest) []models.GroundRoute {
	var routes []models.GroundRoute
	for _, v := range rows {
		m := object(v)
		types := modes(m)
		if len(types) == 0 {
			continue
		}
		kind := types[0]
		if len(types) > 1 {
			kind = "mixed"
		}
		if kind == "flight" {
			continue
		}
		if req.Type != "" && req.Type != "all" && req.Type != kind {
			continue
		}
		if text(m, "departureName") == "" || text(m, "arrivalName") == "" {
			continue
		}
		q := quote("virail", text(m, "carrier"), text(m, "id"), link(m["bookingUrl"]), number(m["price"]), text(m, "currency"), "group_total")
		q.Passengers = ptr(req.Adults)
		q.Provenance = models.PriceLive
		q.Warnings = []string{"provider_summary_without_segments"}
		if number(m["transfers"]) > 0 || kind == "mixed" {
			q.Provenance = models.PriceEstimated
			q.Warnings = append(q.Warnings, "aggregate_price_currencies_not_verified", "through_ticket_not_confirmed")
		}
		r := models.GroundRoute{Provider: "virail", Type: kind, Price: q.Price / float64(max(1, req.Adults)), Currency: q.Currency, PriceProvenance: q.Provenance,
			Duration: int(number(m["durationMin"])), Transfers: int(number(m["transfers"])), Departure: models.GroundStop{Station: text(m, "departureName"), Time: text(m, "departureTime")},
			Arrival: models.GroundStop{Station: text(m, "arrivalName"), Time: text(m, "arrivalTime")}, BookingURL: q.BookingURL, Sources: []models.PriceSource{q}, SourceRefs: q.SourceRefs}
		if _, ok := m["transfers"]; !ok {
			r.TransfersUnknown = true
		}
		if r.Price <= 0 || r.Currency == "" {
			r.Price = 0
			r.PriceProvenance = models.PriceUnavailable
		}
		routes = append(routes, r)
	}
	return routes
}

func mapVirailFlights(rows []any, req FlightRequest) []models.FlightResult {
	var flights []models.FlightResult
	for _, v := range rows {
		m := object(v)
		types := modes(m)
		if len(types) != 1 || types[0] != "flight" {
			continue
		}
		q := quote("virail", text(m, "carrier"), text(m, "id"), link(m["bookingUrl"]), number(m["price"]), text(m, "currency"), "group_total")
		q.Passengers = ptr(req.Adults)
		q.Warnings = []string{"provider_summary_without_segments", "cabin_and_baggage_unknown"}
		q.Provenance = models.PriceLive
		if number(m["transfers"]) > 0 {
			q.Provenance = models.PriceEstimated
			q.Warnings = append(q.Warnings, "aggregate_price_currencies_not_verified", "through_ticket_not_confirmed")
		}
		if q.Price <= 0 || q.Currency == "" {
			q.Provenance = models.PriceUnavailable
		}
		f := models.FlightResult{Provider: "virail", Price: q.Price / float64(req.Adults), Currency: q.Currency, Duration: int(number(m["durationMin"])), Stops: int(number(m["transfers"])),
			BookingURL: q.BookingURL, Sources: []models.PriceSource{q}, SourceRefs: q.SourceRefs, Warnings: q.Warnings, PriceProvenance: q.Provenance,
			Legs: []models.FlightLeg{{DepartureAirport: models.AirportInfo{Name: text(m, "departureName")}, ArrivalAirport: models.AirportInfo{Name: text(m, "arrivalName")},
				DepartureTime: text(m, "departureTime"), ArrivalTime: text(m, "arrivalTime"), Airline: text(m, "carrier")}}}
		if f.Price <= 0 || f.Currency == "" {
			f.Price = 0
			f.PriceProvenance = models.PriceUnavailable
		}
		flights = append(flights, f)
	}
	return flights
}
