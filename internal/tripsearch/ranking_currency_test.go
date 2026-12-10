package tripsearch

import (
	"context"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/flights"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/preferences"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

func TestSearchRanksComparableFareBeforeTopN(t *testing.T) {
	search := func(_ context.Context, _, _ []string, _ string, opts flights.SearchOptions) (*models.FlightSearchResult, error) {
		if opts.Currency != "USD" {
			t.Errorf("requested currency=%q", opts.Currency)
		}
		return &models.FlightSearchResult{Success: true, Flights: []models.FlightResult{
			{Currency: "USD", Price: 0},
			{Currency: "EUR", Price: 1},
			{Currency: "USD", Price: 60, ComparablePrice: 160},
			{Currency: "USD", Price: 90},
			{Currency: "USD", Price: 75},
		}}, nil
	}
	opts := Request{Origin: "HEL", Destination: "AMS", Date: "2027-04-10", TopN: 2, PreferencesOverride: &preferences.Preferences{}}
	res, err := Search(sources.WithUSDQuotes(context.Background()), opts, search, nil)
	if err != nil || res == nil || res.Count != 2 || res.Flights[0].Price != 75 || res.Flights[1].Price != 90 {
		t.Fatalf("got %v err=%v", res, err)
	}
}
