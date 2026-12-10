package hacks

// Live pricing for the MCP tool optimize_nested_rt and the CLI trvl nested.

import (
	"cmp"
	"context"
	"strings"
	"sync"

	"github.com/MikkoParkkola/trvl/internal/flights"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

// LegPricer quotes one ticket. An empty returnDate denotes a one-way.
type LegPricer func(ctx context.Context, origin, dest, date, returnDate string) float64

// DefaultLegPricer keeps native returns separate from one-way combinations.
// The CLI reports savings in EUR, while MCP requests USD.
func DefaultLegPricer(ctx context.Context, origin, dest, date, returnDate string) float64 {
	currency := cmp.Or(sources.RequestCurrency(ctx), "EUR")
	fares := flights.SearchPlanFares(ctx, flights.DefaultClient(), origin, dest, date, flights.SearchOptions{
		ReturnDate: returnDate, Currency: currency, SortBy: models.SortCheapest,
	})
	rows := fares.Native
	if returnDate == "" && fares.Outbound != nil {
		rows = fares.Outbound.Flights
	}
	best := 0.0
	for _, f := range rows {
		if strings.EqualFold(currency, f.Currency) && f.Price > 0 && (best == 0 || f.Price < best) {
			best = f.Price
		}
	}
	return best
}

// priceWindow requests the regular return and the two independent tickets.
func priceWindow(ctx context.Context, a, b, departDate, returnDate string, price LegPricer) VisitWindow {
	w := VisitWindow{DepartDate: departDate, ReturnDate: returnDate}
	var wg sync.WaitGroup
	wg.Go(func() { w.RoundTripFromA = price(ctx, a, b, departDate, returnDate) })
	wg.Go(func() { w.LegFromAToB = price(ctx, a, b, departDate, "") })
	wg.Go(func() { w.LegFromBToA = price(ctx, b, a, returnDate, "") })
	wg.Wait()
	return w
}

// PlanNestedRT quotes the four actual travel dates. The outer ticket spans
// both visits. The inner ticket gets the traveller home between visits.
func PlanNestedRT(ctx context.Context, a, b, w1Depart, w1Return, w2Depart, w2Return string, price LegPricer, k int) []PairingResult {
	if w1Depart == "" || w1Depart >= w1Return || w1Return >= w2Depart || w2Depart >= w2Return {
		return nil
	}
	// All four native searches also fetch one-way legs for return matching.
	// Share one memo so those legs are fetched once across all eight quotes.
	ctx = flights.StartDetectorPass(ctx, flights.SearchOptions{})
	var w1, w2 VisitWindow
	var outer, inner float64
	var wg sync.WaitGroup
	wg.Go(func() { w1 = priceWindow(ctx, a, b, w1Depart, w1Return, price) })
	wg.Go(func() { w2 = priceWindow(ctx, a, b, w2Depart, w2Return, price) })
	wg.Go(func() { outer = price(ctx, a, b, w1Depart, w2Return) })
	wg.Go(func() { inner = price(ctx, b, a, w1Return, w2Depart) })
	wg.Wait()
	w1.OuterRoundTripFromA, w2.RoundTripFromB = outer, inner
	return EnumerateAndRank(w1, w2, k)
}
