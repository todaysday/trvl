package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/tripsearch"
)

func TestFindShowsQuotedCurrencyInSummaryAndSampling(t *testing.T) {
	r := &tripsearch.Result{Count: 3, Flights: []models.FlightResult{
		{Price: 125, Currency: "GBP"},
		{Price: 140, Currency: "USD"},
		{Price: 105},
	}}
	summary := formatFindSummary(r)
	if !strings.Contains(summary, "GBP 125") || strings.Contains(summary, "€") {
		t.Fatalf("wrong fare in summary %q", summary)
	}
	var prompt string
	sampleBestPick(r, func(msg []SamplingMessage, _ int) (string, error) {
		prompt = msg[0].Content.Text
		return "1", nil
	})
	for _, s := range []string{"GBP 125", "USD 140", "105 (currency unknown)"} {
		if !strings.Contains(prompt, s) || strings.Contains(prompt, "€") {
			t.Fatalf("wrong fare in sampling prompt %q", prompt)
		}
	}
}

func TestNaturalHotelDispatchRequestsUSD(t *testing.T) {
	old := searchHotelsFunc
	t.Cleanup(func() { searchHotelsFunc = old })
	var got hotels.HotelSearchOptions
	searchHotelsFunc = func(_ context.Context, _ string, opts hotels.HotelSearchOptions) (*models.HotelSearchResult, error) {
		got = opts
		return &models.HotelSearchResult{Success: true}, nil
	}
	params := naturalSearchParams{Intent: "hotel", Location: "Helsinki", CheckIn: futureDateAfter(30), CheckOut: futureDateAfter(32)}
	_, _, err := dispatchNatural(context.Background(), params, "", nil, nil, nil)
	if err != nil || got.Currency != "USD" {
		t.Fatalf("natural search sent currency %q err=%v", got.Currency, err)
	}
}
