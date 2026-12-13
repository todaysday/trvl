package travelmcp

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func samePriceWinLeg(a, b models.FlightLeg) bool {
	return a.FlightNumber == b.FlightNumber && a.AirlineCode == b.AirlineCode &&
		a.DepartureAirport.Code == b.DepartureAirport.Code && a.ArrivalAirport.Code == b.ArrivalAirport.Code &&
		a.DepartureTime == b.DepartureTime && a.ArrivalTime == b.ArrivalTime
}

// RecheckPriceWinFlight is opt-in. PriceWin has no lookup by fare ID, so
// re-run a single route only when the original itinerary and party are known.
func RecheckPriceWinFlight(ctx context.Context, original models.FlightResult) (map[string]any, error) {
	unsupported := fmt.Errorf("%w: PriceWin needs an original one-way fare, complete segments, cabin, seller and passenger count", ErrUnsupported)
	if original.FareType != "" || original.SelfConnect || len(original.Legs) == 0 || len(original.Legs) != original.Stops+1 {
		return nil, unsupported
	}
	for _, leg := range original.Legs {
		if leg.FlightNumber == "" || leg.AirlineCode == "" || leg.DepartureAirport.Code == "" || leg.ArrivalAirport.Code == "" {
			return nil, unsupported
		}
		for _, stamp := range []string{leg.DepartureTime, leg.ArrivalTime} {
			if dt, ok := models.ParseTemporal(stamp); !ok || dt.Year() <= 1 || !strings.Contains(stamp, "T") {
				return nil, unsupported
			}
		}
	}
	dep := original.Legs[0]
	date, _, _ := strings.Cut(dep.DepartureTime, "T")
	var wanted []models.PriceSource
	for _, q := range original.Sources {
		if q.Provider != "pricewin" || q.Seller == "" || q.Passengers == nil || *q.Passengers < 1 || q.Cabin == "" ||
			q.FareType != "" || q.Price <= 0 || q.SelfConnect != nil && *q.SelfConnect || q.PriceBasis != "group_total" || q.Currency == "" || q.BookingURL == "" ||
			len(q.FlightLegs) != 0 && !slices.EqualFunc(q.FlightLegs, original.Legs, samePriceWinLeg) {
			continue
		}
		for _, ref := range original.SourceRefs {
			if ref.Source == "pricewin" && ref.URL == q.BookingURL {
				if len(q.SourceRefs) == 0 {
					q.SourceRefs = []models.SourceRef{ref}
				}
				wanted = append(wanted, q)
				break
			}
		}
	}
	if len(wanted) == 0 {
		return nil, unsupported
	}
	req := FlightRequest{Origin: dep.DepartureAirport.Code, Destination: original.Legs[len(original.Legs)-1].ArrivalAirport.Code,
		Date: date, Adults: *wanted[0].Passengers, CabinClass: wanted[0].Cabin}
	for _, q := range wanted {
		if q.Cabin != req.CabinClass || *q.Passengers != req.Adults {
			return nil, unsupported
		}
	}
	args, err := flightHistoryRequest(req.Origin, req.Destination, req.CabinClass)
	if err != nil {
		return nil, unsupported
	}
	args["departureDate"], args["adults"], args["language"] = req.Date, req.Adults, "en"
	m, err := priceWinRecheck(ctx, "search_flights_live", "poll_flight_results", args, map[string]any{"offset": 0, "limit": priceWinFlightPageSize})
	if err != nil {
		return nil, err
	}
	if text(m, "origin") != req.Origin || text(m, "destination") != req.Destination || text(m, "departureDate") != req.Date ||
		text(m, "tripType") != "one_way" || text(m, "cabin") != req.CabinClass || number(m["adults"]) != float64(req.Adults) {
		return recheckResult(m, "trip_mismatch", "PriceWin did not confirm the route, dates, passenger count and cabin.", nil), nil
	}
	flights, err := mapPriceWinFlights(m, req)
	if err != nil {
		return nil, err
	}
	var candidates, quotes []models.PriceSource
	for _, f := range flights {
		if f.Stops == original.Stops && slices.EqualFunc(f.Legs, original.Legs, samePriceWinLeg) {
			candidates = append(candidates, f.Sources...)
		}
	}
	status := "matched"
	for _, want := range wanted {
		var matches, exact []models.PriceSource
		for _, q := range candidates {
			if q.Cabin == want.Cabin && q.BookingURL != "" && samePriceWinTerms(want, q) {
				matches = append(matches, q)
				if q.BookingURL == want.BookingURL {
					exact = append(exact, q)
				}
			}
		}
		// A seller can publish multiple fares on the very same flight.
		if len(exact) > 0 {
			matches = exact
		} else if len(matches) == 1 && slices.ContainsFunc(wanted, func(other models.PriceSource) bool {
			return other.BookingURL != want.BookingURL && samePriceWinTerms(other, matches[0])
		}) {
			// Do not substitute one remaining offer for two original variants.
			status = "ambiguous"
			continue
		}
		if len(matches) != 1 {
			if len(matches) > 1 {
				status = "ambiguous"
			} else if status == "matched" {
				status = "not_found"
			}
			continue
		}
		quotes = append(quotes, matches[0])
	}
	out := recheckResult(m, status, "Only matching seller fares for the whole party on this itinerary are shown. One PriceWin page was checked. Seat inventory, ticket rules and checkout prices remain unverified.", quotes)
	out["schedule_checked"], out["fare_checked"] = len(candidates) > 0, out["recheck_status"] == "matched" && m["cached"] == false
	return out, nil
}
