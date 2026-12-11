package hotels

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestMonthlyRentalCheckOut(t *testing.T) {
	for start, end := range map[string]string{
		"2027-01-31": "2027-02-28",
		"2028-01-31": "2028-02-29",
		"2027-12-15": "2028-01-15",
		"2027-02-29": "",
		"":           "",
	} {
		if got := MonthlyRentalCheckOut(start); got != end {
			t.Errorf("from %q got %q want %q", start, got, end)
		}
	}
}

func TestMonthlyOptionDates(t *testing.T) {
	for _, c := range []struct{ start, end, want string }{
		{"2027-01-31", "2027-02-21", ""},
		{"2027-01-31", "2027-02-22", "2027-02-28"},
		{"2028-01-31", "2028-02-22", "2028-02-29"},
		{"2027-01-31", "2027-02-28", ""},
		{"2027-01-31", "2027-03-01", ""},
		{"2026-12-24", "2027-01-21", "2027-01-24"},
		{"2026-12-24", "2027-02-21", ""},
		{"2027-02-02", "2027-02-01", ""},
		{"2027-01-01", "invalid", ""},
	} {
		if got := MonthlyComparisonCheckOut(c.start, c.end); got != c.want {
			t.Errorf("stay %s to %s got %q want %q", c.start, c.end, got, c.want)
		}
	}
	opts := stayOpts(StayAuto, "2027-01-31", "2027-02-22")
	for _, id := range []string{"wunderflats", "blueground", "housinganywhere", "landing", "uniplaces", "anyplace", "spotahome", "flatio", "agoda", "booking", "google_hotels"} {
		want := "2027-02-28"
		switch id {
		case "flatio", "agoda", "booking", "google_hotels":
			want = opts.CheckOut
		}
		got := monthlyProviderOptions(id, opts)
		if got.CheckIn != opts.CheckIn || got.CheckOut != want {
			t.Errorf("%s sent %s to %s", id, got.CheckIn, got.CheckOut)
		}
	}
}

func TestMonthlyOptionCostAndMinimum(t *testing.T) {
	for _, term := range []StayTerm{StayAuto, StayIncludeMonthly} {
		opts := stayOpts(term, "2027-03-01", "2027-03-23")
		cheap, expensive := monthlyRow("blueground", 660), monthlyRow("wunderflats", 880)
		cheap.MinStayMonths, expensive.MinStayNights = 1, 30
		cheap.ComparablePrice, expensive.ComparablePrice = 660, 880
		longer := monthlyRow("anyplace", 500)
		longer.MinStayNights = 32
		twoMonths := monthlyRow("housinganywhere", 400)
		twoMonths.MinStayMonths = 2
		nightly := nightlyRow()
		nightly.Price, nightly.ComparablePrice, nightly.NightlyPrice, nightly.TotalPrice = 35, 35, 35, 770
		nightly.PriceBasis = models.PriceBasisRoomNightly
		rows, omitted := applyStayTerm([]models.HotelResult{nightly, expensive, longer, twoMonths, cheap}, opts)
		if omitted != 2 || len(rows) != 3 {
			t.Fatalf("omitted=%d, kept=%d", omitted, len(rows))
		}
		annotateMonthlyRows(rows, opts)
		sortHotels(rows, "price", 0, 0)
		if rows[0].HotelID != "blueground" || rows[1].HotelID != "h" || rows[2].HotelID != "wunderflats" {
			t.Fatalf("want EUR 660, 770, 880 in stay cost order, got %v", sortedHotelNames(rows))
		}
		flat := rows[0]
		opt := flat.MonthlyOption
		if opt == nil || opt.ComparisonTotal != 660 || opt.Currency != "EUR" || opt.EffectiveNightlyPrice != 30 || opt.RequestedNights != 22 || opt.RentalNights != 31 || opt.RentalCheckOut != "2027-04-01" {
			t.Fatalf("incorrect monthly comparison %+v", opt)
		}
		if flat.Price != 660 || flat.PriceBasis != models.PriceBasisMonthly || flat.NightlyPrice != 0 || flat.TotalPrice != 0 || flat.NightlyEquivalent != 0 || !hasWarning(flat, models.PriceWarningMonthlyRequiresLongerStay) || models.HotelPriceEligibleForFinalTripCost(flat) {
			t.Fatal("monthly option must remain a distinct unconfirmed monthly rent")
		}
		if flat.PriceForRanking() != 30 || rows[2].PriceForRanking() != 40 || rows[1].MonthlyOption != nil {
			t.Fatalf("wrong price keys %v %v", flat.PriceForRanking(), rows[2].PriceForRanking())
		}
		copy := flat.Clone()
		copy.MonthlyOption.ComparisonTotal = 1
		if flat.MonthlyOption.ComparisonTotal != 660 {
			t.Fatal("clone shares mutable comparison")
		}
		if label, ok := MonthlyPriceLabel(flat); !ok || !strings.Contains(label, "2027-04-01") || !strings.Contains(MonthlyRowsNote(rows), "22 requested nights") {
			t.Fatalf("missing comparison note: %q", label)
		}
		opts.MaxPrice = 35
		if kept, _ := filterHotelsCounted(rows, opts); len(kept) != 2 {
			t.Fatal("full EUR 880 rent over 22 nights exceeds a EUR 35/night cap")
		}
	}
}

func TestMonthlyOptionFebruaryAndMixedBilling(t *testing.T) {
	opts := stayOpts(StayAuto, "2027-01-31", "2027-02-22")
	anyplace := monthlyRow("anyplace", 900)
	anyplace.MinStayNights = 30
	flatio := monthlyRow("flatio", 660)
	flatio.ComparablePrice = 880
	nightly := nightlyRow()
	nightly.Sources[0].Provider = "flatio"
	rows, omitted := applyStayTerm([]models.HotelResult{anyplace, flatio, nightly}, opts)
	annotateMonthlyRows(rows, opts)
	if omitted != 1 || len(rows) != 2 || rows[0].MonthlyOption == nil || rows[0].MonthlyOption.RentalNights != 28 || rows[0].PriceForRanking() != 40 || rows[0].MonthlyOption.EffectiveNightlyPrice != 30 || rows[1].MonthlyOption != nil {
		t.Fatalf("incorrect comparison for February, omitted=%d rows=%+v", omitted, rows)
	}
	opts.StayTerm = StayNightly
	if kept, n := applyStayTerm([]models.HotelResult{flatio, nightly}, opts); len(kept) != 1 || n != 1 || kept[0].HotelID != "h" {
		t.Fatal("monthly rent in nightly-only search")
	}
}

func TestMonthlyOptionDispatchAtThreshold(t *testing.T) {
	data, err := os.ReadFile("testdata/spotahome_lisbon.data")
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); _, _ = w.Write(data) }))
	defer server.Close()
	enabled, url, client := spotahomeEnabled, spotahomeBaseURL, spotahomeClient
	spotahomeEnabled, spotahomeBaseURL, spotahomeClient = true, server.URL, server.Client()
	defer func() { spotahomeEnabled, spotahomeBaseURL, spotahomeClient = enabled, url, client }()
	freshHotelBreaker(t)
	for _, tc := range []struct {
		term StayTerm
		end  string
		hits int32
	}{
		{StayAuto, "2027-03-22", 0}, {StayNightly, "2027-03-23", 0}, {StayAuto, "2027-03-23", 1}, {StayIncludeMonthly, "2027-03-23", 2},
	} {
		opts := stayOpts(tc.term, "2027-03-01", tc.end)
		opts.CenterLat, opts.CenterLon = 38.7223, -9.1393
		opts.Sources = []string{"spotahome"}
		result, err := SearchHotelsWithClient(context.Background(), offlineSearchClient(t), "Lisbon", opts)
		if err != nil {
			t.Fatal(err)
		}
		if calls.Load() != tc.hits {
			t.Fatalf("term=%v checkout=%s calls=%d want %d", tc.term, tc.end, calls.Load(), tc.hits)
		}
		if tc.hits > 0 && (len(result.Hotels) == 0 || result.Hotels[0].MonthlyOption == nil || result.Hotels[0].MonthlyOption.RentalCheckOut != "2027-04-01") {
			t.Fatalf("missing monthly option, rows=%d", len(result.Hotels))
		}
	}
}

func TestMonthlyCurrencyMustComeFromListing(t *testing.T) {
	// Two Spotahome cards sharing an amount. Only one has a currency.
	raw := []byte(`[{"_1":2},"marketplace-search-with-filters",{"_3":4},"data",{"_5":6,"_7":8},"initialHomecards",[9,10],"paginatedCount",2,{"_11":12,"_13":14},{"_11":15,"_13":14,"_16":17},"id","missing","displayPrice","550","known","currencyIsoCode","EUR"]`)
	spot, err := parseSpotahomeData(raw, "lisbon")
	if err != nil || len(spot) != 1 || spot[0].HotelID != "known" || spot[0].Currency != "EUR" {
		t.Fatalf("expected only the EUR card, got %+v err=%v", spot, err)
	}

	item := flatioLDItem{URL: "https://www.flatio.com/rent/apartment/125151-paris", Offers: flatioLDOffers{
		Price: "550", PriceSpecification: []byte(`{"referenceQuantity":{"value":30,"unitCode":"DAY"}}`),
	}}
	if _, ok := flatioItemToHotel(item, HotelSearchOptions{Currency: "USD"}); ok {
		t.Fatal("monthly rent without currency would enter the USD budget")
	}
	item.Offers.PriceCurrency = "EUR"
	h, ok := flatioItemToHotel(item, HotelSearchOptions{Currency: "USD"})
	if !ok || h.Currency != "EUR" || h.Sources[0].Currency != "EUR" {
		t.Fatalf("lost explicit EUR rent: %+v", h)
	}
}
