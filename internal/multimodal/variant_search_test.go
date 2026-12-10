package multimodal

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

func TestPlannerHonorsSourceScopeAndReusesIdenticalLegs(t *testing.T) {
	ctx, err := sources.With(context.Background(), []string{"flixbus"})
	if err != nil {
		t.Fatal(err)
	}
	p := NewPlanner(false)
	result, err := p.Plan(ctx, "Paris", "Berlin", "2099-05-01", "EUR")
	if err != nil || !strings.Contains(result.Error, "rome2rio is outside") {
		t.Fatalf("selection ignored: %v %+v", err, result)
	}
	var calls atomic.Int32
	p.Price = func(_ context.Context, l LegSpec) (PricedLeg, bool) {
		calls.Add(1)
		return PricedLeg{Mode: l.Mode, From: l.From, To: l.To, Price: 20, Currency: l.Currency}, true
	}
	rows := []models.GroundRoute{{Type: "bus"}, {Type: "train"}, {Type: "bus"}}
	for i := 1; i <= 2; i++ {
		itineraries := p.priceRoutes(context.Background(), "A", "B", "2099-01-01", "EUR", rows)
		if len(itineraries) != 3 || int(calls.Load()) != 2*i {
			t.Fatalf("got %d itineraries after %d calls", len(itineraries), calls.Load())
		}
	}
}

func TestRepeatedDiscoveryDoesNotCrowdOutBestLiveFare(t *testing.T) {
	var rows []models.GroundRoute
	for i := 0; i < maxRoutesPriced; i++ {
		rows = append(rows, route2("bus", "Hub", "train", "A", "B", 10, "EUR"))
	}
	rows = append(rows, route2("ferry", "Port", "bus", "A", "B", 100, "EUR"))
	p := plannerWith(discoverFixed(rows...), fakePricer{
		"bus":   {Price: 5, Currency: "EUR"},
		"train": {Price: 80, Currency: "EUR"},
		"ferry": {Price: 10, Currency: "EUR"},
	}.price)
	p.MaxItineraries = 1
	plan, err := p.Plan(context.Background(), "A", "B", "2027-06-01", "EUR")
	if err != nil || len(plan.Itineraries) != 1 || plan.Itineraries[0].TotalPrice != 15 || len(plan.Notes) == 0 {
		t.Fatalf("best chain lost: %+v err=%v", plan, err)
	}
}
