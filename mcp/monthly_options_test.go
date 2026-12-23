package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
)

func testMonthlyComparison() models.HotelResult {
	return models.HotelResult{
		Name: "Monthly flat", HotelID: "lease-1", Currency: "USD", Price: 660, ComparablePrice: 660,
		HeadlineProvider: "wunderflats", PriceBasis: models.PriceBasisMonthly, PriceWarnings: []string{models.PriceWarningMonthlyRequiresLongerStay},
		MonthlyOption: &models.MonthlyRentOption{
			RequestedNights: 22, RentalNights: 28, RentalCheckOut: "2027-03-01",
			Currency: "USD", ComparisonTotal: 660, EffectiveNightlyPrice: 30,
		},
		// Even if a provider supplies a room, it belongs to the longer lease.
		RoomTypes: []models.Room{{Name: "Whole flat", Price: 660, PriceBasis: models.PriceBasisRoomTotal, Currency: "USD"}},
	}
}

func TestMonthlyComparisonInMCP(t *testing.T) {
	stubNightlyAndMonthly(t)
	flat := testMonthlyComparison()
	rows := []models.HotelResult{flat, {Name: "Exact hotel", HotelID: "/g/nightly", Price: 39, PriceBasis: models.PriceBasisRoomNightly, Currency: "USD"}}
	searchHotelsFunc = func(_ context.Context, _ string, opts hotels.HotelSearchOptions) (*models.HotelSearchResult, error) {
		if opts.CheckOut != "2027-02-23" {
			t.Errorf("requested checkout changed: %v", opts.CheckOut)
		}
		return &models.HotelSearchResult{Success: true, Count: len(rows), Hotels: rows}, nil
	}
	var checks atomic.Int32
	getRoomAvailabilityWithOptsFunc = func(_ context.Context, opts hotels.RoomSearchOptions) (*hotels.RoomAvailability, error) {
		checks.Add(1)
		if opts.HotelID != "/g/nightly" || opts.CheckOut != "2027-02-23" {
			t.Errorf("verified wrong listing or dates: %s %s", opts.HotelID, opts.CheckOut)
		}
		return &hotels.RoomAvailability{}, nil
	}
	args := map[string]any{"compact": false, "min_price": 0, "max_price": 10000, "location": "Vienna", "check_in": "2027-02-01", "check_out": "2027-02-23", "sort": "price"}
	for _, tool := range []string{"search_hotels", "search_hotels_with_details"} {
		request := args
		if tool == "search_hotels_with_details" {
			request = mergeArgs(args, nil)
			delete(request, "compact")
		}
		r := callGroundTool(t, tool, request)
		data, _ := json.Marshal(r.structured)
		if r.isError || !strings.Contains(string(data), "2027-03-01") || !strings.Contains(string(data), `"comparison_total":660`) || strings.Contains(string(data), `"verified_rate":`) {
			t.Errorf("%s monthly row or summary wrong: %.500s %.500s", tool, r.userText, data)
		}
	}
	checks.Store(0)
	args["max_candidates"] = 1
	s := NewServer()
	for _, onlyMonthly := range []bool{false, true} {
		if onlyMonthly {
			rows = rows[:1]
		}
		summary, resp, failed := callTool(t, s, "search_accommodations", args)
		var body accommodationSearchResponse
		raw, _ := json.Marshal(resp)
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Fatal(err)
		}
		if failed || len(body.MonthlyAlternatives) != 1 || !strings.Contains(string(raw), "2027-03-01") || body.MonthlyAlternatives[0].MonthlyOption.ComparisonTotal != 660 {
			t.Fatalf("full month absent: %.500s %.500s", summary, raw)
		}
		if checks.Load() != 1 || body.CandidateCount != len(rows)-1 || body.BookingReadyCount != 0 || body.FinalTripCostReadyCount != 0 {
			t.Fatalf("wrong exact-date counts, %d checks: %.500s", checks.Load(), raw)
		}
		if !onlyMonthly && (len(body.Candidates) != 1 || body.Candidates[0].Name != "Exact hotel") {
			t.Fatal("monthly comparison crowded out exact dates")
		}
		if onlyMonthly && (body.Count != 0 || len(body.RejectedOffers) != 0 || len(body.Candidates) > 0) {
			t.Fatal("monthly rent became an exact-date offer")
		}
	}
}

func TestMonthlyAlternativesCapsAndCurrency(t *testing.T) {
	h := testMonthlyComparison()
	for _, tc := range []struct {
		maxTotal float64
		currency string
		want     int
	}{
		{659, "USD", 0}, {660, "USD", 1}, {670, "EUR", 0},
	} {
		exact, alternatives, omitted := separateMonthlyAlternatives([]models.HotelResult{{Name: "A"}, h, {Name: "B"}, h}, models.AccommodationNeed{Currency: tc.currency, MaxTotalPrice: tc.maxTotal}, "USD", 1)
		if len(exact) != 2 || exact[0].Name != "A" || exact[1].Name != "B" || len(alternatives) != tc.want || omitted != tc.want {
			t.Errorf("wrong monthly filtering %+v, %d rows + %d omitted", tc, len(alternatives), omitted)
		}
	}
}

func TestMonthlyAlternativesShareReplyBudget(t *testing.T) {
	opt := testMonthlyComparison().MonthlyOption
	resp := accommodationSearchResponse{
		Offers:                     []models.AccommodationOffer{{OfferID: "exact-1", PropertyName: "Exact hotel", CriteriaMatched: true}},
		MonthlyAlternativesOmitted: 2,
	}
	for i := 0; i < 8; i++ {
		resp.MonthlyAlternatives = append(resp.MonthlyAlternatives, monthlyAlternative{
			Name: strings.Repeat("A", 9000), MonthlyOption: opt, PriceBasis: models.PriceBasisMonthly,
		})
	}
	resp.MonthlyAlternatives[0].HotelID = "first-monthly"
	got := fullAccommodationPage(t, resp)
	shown := len(got.MonthlyAlternatives)
	if shown < 1 || shown != 8 || got.MonthlyAlternatives[0].HotelID != "first-monthly" ||
		got.MonthlyAlternativesOmitted != 10-shown || got.BudgetOmitted != 0 || len(got.Offers) != 1 ||
		got.Offers[0].OfferID != "exact-1" || got.MatchingCount != 1 {
		t.Fatalf("received %d monthly comparisons, omitted %d, matched %d", shown, got.MonthlyAlternativesOmitted, got.MatchingCount)
	}
}

func TestMonthlyRentBudgetUsesFullConvertedRent(t *testing.T) {
	h := testMonthlyComparison()
	h.Price, h.Currency = 600, "EUR"
	h.MonthlyOption.Currency, h.MonthlyOption.ComparisonTotal = "EUR", 600
	h.PerNightKey, h.MonthlyOption.EffectiveNightlyPrice = 21, 27.27
	need := models.AccommodationNeed{Currency: "USD", MaxTotalPrice: 660, CheckIn: "2027-02-01", CheckOut: "2027-02-23"}
	count := func(want int) {
		t.Helper()
		checked, monthly, _ := separateMonthlyAlternatives([]models.HotelResult{h}, need, "USD", 1)
		if len(checked) != 0 || len(monthly) != want {
			t.Fatalf("max %.2f, checkout %s: got %d monthly and %d checked, want %d monthly", need.MaxTotalPrice, need.CheckOut, len(monthly), len(checked), want)
		}
		if want > 0 && (monthly[0].Price != 600 || monthly[0].Currency != "EUR" || monthly[0].ComparableCurrency != "USD" || monthly[0].ComparablePrice != 660) {
			t.Fatalf("lost conversion or original amount: %+v", monthly[0])
		}
	}
	count(1)
	need.MaxTotalPrice = 659.99
	count(0)
	need.MaxTotalPrice = 660
	h.ComparablePrice = 0
	count(0)
	h.ComparablePrice = 660
	h.PriceWarnings = []string{models.PriceWarningCurrencyNotConverted}
	count(0)
	h.PriceWarnings = nil
	h.MonthlyOption.ComparisonTotal = 800
	count(0)
	h.MonthlyOption = nil
	need.CheckOut = "2027-03-01"
	count(1)
	need.CheckOut = "2027-03-02"
	count(0)
	need.MaxTotalPrice = 0
	count(1)
}

func TestMonthlyListingsKeepVerificationSlots(t *testing.T) {
	stubNightlyAndMonthly(t)
	var rows []models.HotelResult
	searchHotelsFunc = func(_ context.Context, _ string, _ hotels.HotelSearchOptions) (*models.HotelSearchResult, error) {
		return &models.HotelSearchResult{Success: true, Count: len(rows), Hotels: rows}, nil
	}
	var checks atomic.Int32
	getRoomAvailabilityWithOptsFunc = func(_ context.Context, opts hotels.RoomSearchOptions) (*hotels.RoomAvailability, error) {
		checks.Add(1)
		if opts.HotelID != "/g/nightly" {
			t.Errorf("monthly listing sent to room lookup: %s", opts.HotelID)
		}
		return &hotels.RoomAvailability{}, nil
	}
	for _, tc := range []struct {
		co    string
		price float64
	}{
		{"2027-02-23", 0},
		{"2027-03-01", 660},
		{"2027-04-01", 660},
	} {
		monthly := models.HotelResult{Name: "Flat", HotelID: "/g/flat", PriceBasis: models.PriceBasisMonthly, Price: tc.price, Currency: "USD", MinStayMonths: 1}
		rows = []models.HotelResult{monthly, monthly, {Name: "Hotel", HotelID: "/g/nightly", Price: 40, Currency: "USD", PriceBasis: models.PriceBasisRoomNightly}}
		args := map[string]any{"compact": false, "min_price": 0, "max_price": 10000, "location": "Vienna", "check_in": "2027-02-01", "check_out": tc.co, "max_candidates": 1}
		checks.Store(0)
		summary, structured, failed := callTool(t, NewServer(), "search_accommodations", args)
		var body accommodationSearchResponse
		raw, _ := json.Marshal(structured)
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Fatal(err)
		}
		if failed || checks.Load() != 1 || body.CandidateCount != 1 || len(body.MonthlyAlternatives) != 1 || body.MonthlyAlternativesOmitted != 1 ||
			len(body.Candidates) != 1 || body.Candidates[0].Name != "Hotel" || strings.Contains(summary, "longer monthly") {
			t.Fatalf("wrong verification counts, %d calls: %s %.500s", checks.Load(), summary, raw)
		}
		alt := body.MonthlyAlternatives[0]
		if alt.MonthlyOption != nil || alt.Price != tc.price || alt.PriceUnavailable != (tc.price == 0) || alt.MinStayMonths != 1 {
			t.Fatalf("wrong rent or limitations: %+v", alt)
		}
		delete(args, "max_candidates")
		args["max_hotels"] = 1
		detail := callGroundTool(t, "search_hotels_with_details", args)
		names := hotelNamesIn(detail.structured["hotels"])
		if detail.isError || checks.Load() != 2 || len(names) != 2 || names[0] != "Flat" || names[1] != "Hotel" {
			t.Fatalf("details lost exact hotel or exceeded caps, %d calls: %v", checks.Load(), names)
		}
	}
}

func TestMonthlyOversizeListingPreservesVerifiedDetails(t *testing.T) {
	monthly := testMonthlyComparison()
	monthly.Name = strings.Repeat("X", replyBudget)
	exact := models.HotelResult{Name: "Hotel", Price: 40}
	rows := []hotelWithDetails{{HotelResult: monthly}, {HotelResult: exact, hotelDetailsFields: hotelDetailsFields{VerifiedRate: &hotelVerifiedRate{Price: 40}}}}
	_, structured, err := fitHotelDetailsReply(hotelSearchRequest{}, &models.HotelSearchResult{Success: true, Count: 2}, models.AccommodationNeed{}, rows)
	if err != nil {
		t.Fatal(err)
	}
	got := structured.(hotelDetailsSearchResponse)
	if got.BudgetOmitted != 1 || len(got.Hotels) != 1 || got.Hotels[0].VerifiedRate == nil {
		t.Fatal("monthly listing displaced verified room")
	}
	resp := accommodationSearchResponse{Success: true, TotalAvailable: 2, Count: 1, Offers: []models.AccommodationOffer{{OfferID: "verified"}}, MonthlyAlternatives: []monthlyAlternative{{Name: monthly.Name, MonthlyOption: monthly.MonthlyOption}}}
	gotSearch := fullAccommodationPage(t, resp)
	if len(gotSearch.Offers) != 1 || gotSearch.MonthlyAlternativesOmitted != 0 || len(gotSearch.MonthlyAlternatives) != 1 {
		t.Fatal("monthly listing displaced matched offer")
	}
}

func fullAccommodationPage(t *testing.T, resp accommodationSearchResponse) accommodationSearchResponse {
	t.Helper()
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	c := searchCapture{server: NewServer(), tool: "search_accommodations", category: searchCategory("search_accommodations")}
	_, raw, err := c.prepareSearchPages(resp)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	var page accommodationSearchResponse
	if err = json.Unmarshal(data, &page); err != nil {
		t.Fatal(err)
	}
	return page
}
