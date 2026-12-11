package ground

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
	"golang.org/x/time/rate"
)

func TestGroundSelectionAndModeGate(t *testing.T) {
	for _, id := range sources.Valid(sources.Ground) {
		ids, err := ValidateProviderNames([]string{id})
		if err != nil || len(ids) != 1 || ids[0] != id || len(ProviderModes(id)) == 0 {
			t.Errorf("unavailable catalog entry %s: %v, %v", id, ids, err)
		}
	}
	for _, id := range []string{"distribusion", "12go", "virail", "ferryhopper", "transitous", "swiss_transport"} {
		if !slices.Contains(ProviderModes(id), "ferry") {
			t.Errorf("lost ferry support for %s", id)
		}
	}
	opts := SearchOptions{Sources: []string{"db"}, Providers: []string{"12go"}, NoCache: true, NoHacks: true}
	if _, err := SearchByName(context.Background(), "London", "Paris", "2099-06-07", opts); err == nil || !strings.Contains(err.Error(), "outside") {
		t.Fatalf("contradictory sources accepted: %v", err)
	}
	swapGroundBreaker(t)
	for _, id := range []string{"eurostar", "trainline", "flixbus"} {
		groundBreaker.RecordFailure(id)
	}
	opts.Sources = nil
	opts.Providers = []string{"eurostar", "trainline", "flixbus"}
	opts.Type = " Ferry "
	res, err := SearchByName(context.Background(), "London", "Paris", "2099-06-07", opts)
	if err != nil || len(res.ProviderStatuses) != 3 {
		t.Fatalf("mode gate: %v %#v", err, res)
	}
	for _, s := range res.ProviderStatuses {
		if s.Status != models.StatusSkipped || s.Reason != models.ReasonUnsupported {
			t.Fatalf("incompatible channel launched: %+v", s)
		}
	}
}

func TestGroundSeparateCalendarSuggestions(t *testing.T) {
	var resp eurostarGQLResponse
	if err := json.Unmarshal([]byte(`{"data":{"cheapestFaresSearch":[{"cheapestFares":[{"date":"2027-02-09","price":70},{"date":"2027-02-10","price":31},{"date":"2027-02-10","price":30}]}]}}`), &resp); err != nil {
		t.Fatal(err)
	}
	rows, err := buildEurostarRoutes(resp, EurostarStation{City: "London"}, EurostarStation{City: "Paris"}, "EUR", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	statuses := []models.ProviderStatus{{ID: "eurostar", Status: models.StatusOK, Results: 3}}
	same, other := splitGroundDates(rows, "2027-02-09", 0, statuses)
	if len(same) != 1 || same[0].FareDate != "2027-02-09" || same[0].Price != 70 || len(other) != 1 || other[0].Price != 30 || other[0].Date != "2027-02-10" || statuses[0].Results != 1 {
		t.Fatalf("dates mixed: %+v %+v %+v", same, other, statuses)
	}
	if got := filterGroundRoutes([]models.GroundRoute{{Type: "fly"}, {Type: "mixed"}}, SearchOptions{}); len(got) != 1 || got[0].Type != "mixed" {
		t.Fatalf("flight-only discovery: %v", got)
	}
}

func TestGroundFlixPartyAndLocationReuse(t *testing.T) {
	var places, fares atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path == flixbusAutocomplete {
			places.Add(1)
			name := q.Get("q")
			_ = json.NewEncoder(w).Encode([]flixbusAutocompleteItem{{ID: "id-" + name, Name: name, IsFlixbusCity: true}})
			return
		}
		fares.Add(1)
		if q.Get("products") != `{"adult":2}` || q.Get("price_max") != "50" || q.Get("currency") != "USD" {
			t.Errorf("party query %v", q)
		}
		from, to := q.Get("from_city_id"), q.Get("to_city_id")
		_, _ = fmt.Fprintf(w, `{"trips":[{"results":{"a":{"uid":"a","status":"available","departure":{"city_id":%q},"arrival":{"city_id":%q},"price":{"total":48},"available":{"seats":2}},"b":{"uid":"b","status":"available","price":{"total":3},"available":{"seats":1}}}}]}`, from, to)
	}))
	defer srv.Close()
	old, limiter := httpClient, flixbusLimiter
	httpClient = &http.Client{Transport: &urlRewriter{base: srv.URL}}
	flixbusLimiter = rate.NewLimiter(rate.Inf, 1)
	t.Cleanup(func() { httpClient, flixbusLimiter = old, limiter })
	isolateGroundBreaker(t)
	opts := SearchOptions{Sources: []string{"flixbus"}, ReturnDate: "2099-06-09", Adults: 2, MaxPrice: 25, Currency: "USD", NoCache: true, NoHacks: true}
	res, err := SearchByName(context.Background(), "Berlin", "Munich", "2099-06-07", opts)
	if err != nil || len(res.Routes) != 2 || fares.Load() != 2 || places.Load() != 2 {
		t.Fatalf("locations=%d searches=%d result=%+v err=%v", places.Load(), fares.Load(), res, err)
	}
	for _, r := range res.Routes {
		if r.Price != 24 || r.Currency != "USD" || len(r.Sources) != 1 || r.Sources[0].Price != 48 || r.Sources[0].PriceBasis != "group_total" || *r.Sources[0].Passengers != 2 || !strings.Contains(r.BookingURL, "adult=2") {
			t.Fatalf("incorrect quote %+v", r)
		}
	}
}

func TestGroundFerryAndTrainVariants(t *testing.T) {
	var resp trainlineJourneySearchResponse
	if err := json.Unmarshal([]byte(mockTrainlineResponse), &resp); err != nil {
		t.Fatal(err)
	}
	rows, err := parseTrainlineResults(resp, "Paris", "Amsterdam", "2026-06-15", "EUR")
	if err != nil || len(rows) < 2 {
		t.Fatal(err)
	}
	r := rows[1]
	if len(r.Legs) != 2 || r.Legs[1].Provider != "FlixBus" || len(r.Sources) != 2 || r.Sources[1].RateID != "t2b" || r.Price != 45.5 {
		t.Fatalf("lost alternatives: %+v", r)
	}
	trip := ferryhopperItinerary{Segments: []ferryhopperSegment{{Operator: "A", Accommodations: []ferryhopperAccommodation{{Name: "deck", PriceCents: 4500}, {Name: "cabin", PriceCents: 6000}}}, {Operator: "B"}}}
	ferry := ferryhopperBuildRoutes([]ferryhopperItinerary{trip})[0]
	if ferry.Price != 0 || len(ferry.Legs) != 2 || ferry.Legs[1].Provider != "B" || len(ferry.Sources[0].SegmentSources) != 2 {
		t.Fatalf("partial fare presented as a through ticket %+v", ferry)
	}
	trip.Segments[1].Accommodations = []ferryhopperAccommodation{{Name: "deck", PriceCents: 1800}}
	ferry = ferryhopperBuildRoutes([]ferryhopperItinerary{trip})[0]
	if ferry.Price != 63 || ferry.PriceProvenance != models.PriceEstimated || len(ferry.Sources[0].SegmentSources) != 3 {
		t.Fatalf("segment fares lost %+v", ferry)
	}
}

func TestGroundRequestCurrencyDoesNotOverrideQuote(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, regiojetLocations) {
			_, _ = fmt.Fprint(w, `[]`)
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, flixbusSearch):
			if r.URL.Query().Get("currency") != "USD" {
				t.Errorf("FlixBus request %s lacks USD", r.URL)
			}
			_, _ = fmt.Fprint(w, `{"trips":[{"results":{"a":{"status":"available","price":{"total":21,"currency":"eur"}}}}]}`)
		case strings.HasSuffix(r.URL.Path, regiojetSearch):
			if r.URL.Query().Get("currency") != "EUR" || r.Header.Get("X-Currency") != "EUR" {
				t.Errorf("RegioJet must request supported EUR instead of labeling its fallback USD: %s %+v", r.URL, r.Header)
			}
			_, _ = fmt.Fprint(w, `{"currency":"USD","routes":[{"departureTime":"2099-06-07T12:00:00","arrivalTime":"2099-06-07T14:00:00","priceFrom":390,"priceTo":410,"currency":"CZK"}]}`)
		default:
			t.Errorf("unexpected request %s", r.URL)
		}
	}))
	defer srv.Close()
	old, fb, rj := httpClient, flixbusLimiter, regiojetLimiter
	httpClient = &http.Client{Transport: &urlRewriter{base: srv.URL}}
	flixbusLimiter, regiojetLimiter = rate.NewLimiter(rate.Inf, 1), rate.NewLimiter(rate.Inf, 1)
	regiojetLocationCacheMu.Lock()
	cached := regiojetLocationCache
	regiojetLocationCache = []regiojetCountry{{Cities: []regiojetCityRaw{{ID: 1, Name: "Prague"}, {ID: 2, Name: "Brno"}}}}
	regiojetLocationCacheMu.Unlock()
	t.Cleanup(func() {
		httpClient, flixbusLimiter, regiojetLimiter = old, fb, rj
		regiojetLocationCacheMu.Lock()
		regiojetLocationCache = cached
		regiojetLocationCacheMu.Unlock()
	})
	ctx := context.Background()
	opts := SearchOptions{Currency: "USD"}
	rows, err := SearchFlixBus(ctx, "a", "b", "2099-06-07", opts)
	if err != nil || len(rows) != 1 || rows[0].Currency != "EUR" || rows[0].Price != 21 {
		t.Fatalf("FlixBus rows=%+v err=%v", rows, err)
	}
	rows, err = SearchRegioJet(ctx, 1, 2, "2099-06-07", opts)
	if err != nil || len(rows) != 1 || rows[0].Currency != "CZK" || rows[0].Price != 390 || rows[0].PriceMax != 410 {
		t.Fatalf("RegioJet rows=%+v err=%v", rows, err)
	}
}

func TestDBCurrencyIsNotRequestedCurrency(t *testing.T) {
	rows := parseDBVerbindungen([]dbVerbindung{
		{VerbindungsAbschnitte: []dbAbschnitt{{}}, AbPreis: &dbPreis{Betrag: 21.5, Waehrung: "eur"}},
		{VerbindungsAbschnitte: []dbAbschnitt{{}}, AngebotsPreis: &dbPreis{Betrag: 15}},
	}, DBStation{}, DBStation{}, "USD")
	if len(rows) != 2 || rows[0].Currency != "EUR" || rows[1].Currency != "" || rows[1].Price != 15 {
		t.Fatalf("unexpected DB prices %+v", rows)
	}
	normalizeGroundCurrencies(context.Background(), rows[1:], "USD", func(context.Context, float64, string, string) (float64, bool) {
		t.Fatal("an unknown currency should never be converted")
		return 0, false
	})
	if rows[1].ComparablePrice != 0 || groundWithinBudget(rows[1], 20) {
		t.Fatalf("unknown currency compared as USD %+v", rows[1])
	}
}
