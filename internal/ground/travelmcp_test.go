package ground

import (
	"context"
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/testutil"
)

func TestMCPGroundPartialResultAndSourceSelection(t *testing.T) {
	testutil.ConfigureMCPSource(t, "virail", map[string]func(map[string]any) any{"search_transport": func(args map[string]any) any {
		if args["adults"] != float64(2) {
			t.Errorf("party: %#v", args)
		}
		return map[string]any{"status": "partial", "trips": []any{map[string]any{"id": "train-1", "transport": []any{"train"}, "carrier": "Rail", "departureName": "Berlin Hbf", "arrivalName": "Hamburg Hbf", "departureTime": "2027-04-01T10:00+02:00", "arrivalTime": "2027-04-01T12:00+02:00", "price": 50, "currency": "EUR", "transfers": 0}}}
	}})
	opts := SearchOptions{Sources: []string{"virail"}, Adults: 2, Currency: "EUR", NoCache: true, NoHacks: true}
	result, err := SearchByName(context.Background(), "Berlin", "Hamburg", "2027-04-01", opts)
	if err != nil || result == nil || len(result.Routes) != 1 || len(result.ProviderStatuses) != 1 || result.ProviderStatuses[0].ID != "virail" || result.ProviderStatuses[0].Status != models.StatusPartial {
		t.Fatalf("partial result: %#v %v", result, err)
	}
	if len(result.Routes[0].SourceRefs) != 1 || result.Routes[0].SourceRefs[0].ID != "train-1" {
		t.Fatal("source reference lost")
	}
	opts.ExcludeProviders = []string{"virail"}
	none, err := SearchByName(context.Background(), "Berlin", "Hamburg", "2027-04-01", opts)
	if err != nil || len(none.Routes) != 0 || len(none.ProviderStatuses) != 0 {
		t.Fatal("excluded source was queried")
	}
}

func TestMCPGroundCacheScopeAndOfferTerms(t *testing.T) {
	a := SearchOptions{Sources: []string{"virail"}, Adults: 1, Currency: "EUR"}
	b := a
	b.Adults = 2
	ka, _ := groundNegKey("A", "B", "2027-04-01", a, "all")
	kb, _ := groundNegKey("A", "B", "2027-04-01", b, "all")
	if ka == kb || groundTripKey("A", "B", "2027-04-01", a) == groundTripKey("A", "B", "2027-04-01", b) {
		t.Fatal("party scope lost in cache")
	}
	b = a
	b.Sources = []string{"db"}
	kb, _ = groundNegKey("A", "B", "2027-04-01", b, "all")
	if ka == kb {
		t.Fatal("source scope lost in negative cache")
	}
	r := models.GroundRoute{Provider: "virail", Price: 50, Currency: "EUR", Sources: []models.PriceSource{{Provider: "virail", Price: 50, Currency: "EUR", Seat: "A"}}}
	other := r.Clone()
	other.Sources[0].Seat = "B"
	if len(filterGroundRoutes([]models.GroundRoute{r, other}, SearchOptions{})) != 2 {
		t.Fatal("same-price distinct offer terms dropped before merge")
	}
}

func TestMCPGroundCurrencyNormalizationKeepsRawGroupQuote(t *testing.T) {
	party := 2
	rows := []models.GroundRoute{{Provider: "virail", Price: 100, Currency: "USD", PriceProvenance: models.PriceLive, Type: "train", Departure: models.GroundStop{City: "A", Station: "Main", Time: "2027-04-01T10:00"}, Arrival: models.GroundStop{City: "B", Station: "Main", Time: "2027-04-01T11:00"}, Sources: []models.PriceSource{{Provider: "virail", Price: 200, Currency: "USD", PriceBasis: "group_total", Passengers: &party, Provenance: models.PriceLive}}}}
	normalizeGroundCurrencies(context.Background(), rows, "EUR", func(_ context.Context, amount float64, from, to string) (float64, bool) { return amount * 0.8, true })
	rows = models.ResolveGroundSources(rows)
	if len(rows) != 1 || rows[0].Price != 80 || rows[0].Currency != "EUR" || rows[0].Sources[0].Price != 200 || rows[0].Sources[0].Currency != "USD" {
		t.Fatalf("FX quote changed: %#v", rows)
	}
}

func TestMCPCapturedGroundQuotesDedupPreservesOfferTerms(t *testing.T) {
	base := models.GroundRoute{Provider: "fixture", Type: "train", Price: 25, Currency: "EUR", PriceProvenance: models.PriceLive}
	models.EnsureGroundSourceQuotes(&base)
	other := base.Clone()
	other.Sources[0].RetrievedAt = base.Sources[0].RetrievedAt.Add(time.Second)
	refundable := base.Clone()
	value := true
	refundable.Sources[0].Refundable = &value
	got := filterGroundRoutes([]models.GroundRoute{base, other, refundable}, SearchOptions{})
	if len(got) != 2 {
		t.Fatalf("got %d routes: duplicate acquisition must collapse and distinct terms must survive", len(got))
	}
}

func TestMCPGroundRoundTripStartsDirectionsTogether(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	started := make(chan string, 2)
	release := make(chan struct{})
	opts := SearchOptions{Sources: []string{"virail"}, NoHacks: true, SearchOverride: func(ctx context.Context, from, to, date string, opts SearchOptions) (*models.GroundSearchResult, error) {
		started <- from
		select {
		case <-release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return &models.GroundSearchResult{Success: true, Count: 1, Routes: []models.GroundRoute{{Provider: "virail", Price: 10, Currency: "EUR"}}}, nil
	}}
	type outcome struct {
		result *models.GroundSearchResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := searchRoundTripByName(ctx, "Berlin", "Prague", "2027-06-01", "2027-06-04", opts)
		done <- outcome{result, err}
	}()
	for i := 0; i < 2; i++ {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("round trip serialized its two source budgets")
		}
	}
	close(release)
	got := <-done
	if got.err != nil || got.result.Count != 2 || got.result.Routes[0].Direction == got.result.Routes[1].Direction {
		t.Fatalf("concurrent round trip lost a direction: %#v %v", got.result, got.err)
	}
}
