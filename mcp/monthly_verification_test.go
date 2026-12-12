package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

func monthlyQuoteFixture(opts hotels.RentalDetailOptions, price float64) map[string]any {
	return map[string]any{
		"checked_stay": map[string]any{"check_in": opts.CheckIn, "check_out": opts.CheckOut, "requested_check_out": opts.RequestedCheckOut},
		"available":    true, "quote_status": "ok", "stay_price_verified": true, "occupancy_matches_request": true,
		"stay_quote": map[string]any{"check_in": opts.CheckIn, "check_out": opts.CheckOut, "total_price": price,
			"taxes_included": true, "fees_included": true, "party_pricing_verified": true, "occupancy_verified": true, "currency": "USD"},
	}
}

func TestMonthlyShortlistChecksDatedTotalBeforeBudget(t *testing.T) {
	stubNightlyAndMonthly(t)
	t.Setenv(smartToolModeEnv, "core")
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	old := rentalListingDetails
	t.Cleanup(func() { rentalListingDetails = old })
	var calls atomic.Int32
	searchHotelsFunc = func(_ context.Context, _ string, opts hotels.HotelSearchOptions) (*models.HotelSearchResult, error) {
		var rows []models.HotelResult
		for i := 1; i <= 6; i++ {
			id := fmt.Sprint(i)
			h := testMonthlyComparison()
			h.HeadlineProvider, h.Name, h.HotelID = "anyplace", "Lease "+id, id
			h.SourceRefs = []models.SourceRef{
				{Source: "anyplace", ID: id}, {Source: "anyplace", URL: "https://www.anyplace.com/listings/miami/flat-" + id},
			}
			rows = append(rows, h)
		}
		return &models.HotelSearchResult{Success: true, Count: len(rows), Hotels: rows}, nil
	}
	rentalListingDetails = func(ctx context.Context, ref models.SourceRef, opts hotels.RentalDetailOptions) (map[string]any, error) {
		calls.Add(1)
		if sources.ContextKey(ctx) != "anyplace" || opts.CheckOut != "2027-03-01" || opts.RequestedCheckOut != "2027-02-23" || opts.Adults != 2 || opts.Rooms != 1 {
			t.Errorf("lost source or lease: %+v %+v", ref, opts)
		}
		facts := monthlyQuoteFixture(opts, 660)
		q := facts["stay_quote"].(map[string]any)
		switch ref.ID {
		case "1":
			q["total_price"] = 810.0
		case "2":
			q["total_price"] = 670.0
		case "3":
			q["source_rent_total"] = 570.0
			q["upfront_payment"], q["move_in_payment"], q["during_stay_payment"] = 460.0, 500.0, 0.0
			q["refundable_deposit_total"], q["refundable_deposits_included"] = 300.0, false
			facts["security_deposit"] = map[string]any{"amount": 300.0, "currency": "USD", "refundable": true}
		case "4":
			facts["available"] = false
		case "5":
			return nil, fmt.Errorf("offline")
		default:
			t.Errorf("exceeded verification cap: %s", ref.ID)
		}
		return facts, nil
	}
	args := map[string]any{"location": "Miami", "check_in": "2027-02-01", "check_out": "2027-02-23", "adults": 2, "max_candidates": 2, "max_total_price": 700, "sources": []any{"anyplace"}}
	s := NewServer()
	read := func() accommodationSearchResponse {
		t.Helper()
		calls.Store(0)
		summary, body, failed := callTool(t, s, "search_accommodations", args)
		if failed {
			t.Fatal(summary)
		}
		raw, _ := json.Marshal(body)
		var resp accommodationSearchResponse
		if err := json.Unmarshal(raw, &resp); err != nil {
			t.Fatal(err)
		}
		return resp
	}
	resp := read()
	if resp.Count != 0 || resp.CandidateCount != 0 || calls.Load() != 3 || resp.MonthlyVerification == nil || resp.MonthlyVerification.OverBudget != 1 || len(resp.MonthlyAlternatives) != 2 || resp.MonthlyAlternatives[0].HotelID != "3" || resp.MonthlyAlternatives[1].HotelID != "2" {
		t.Fatalf("dated ranking failed, calls %d %+v", calls.Load(), resp)
	}
	cost := resp.MonthlyAlternatives[0].Cost
	if cost == nil || cost.Tier != "confirmed" || cost.KnownTotal != 660 || cost.KnownCharges == nil || *cost.KnownCharges != 90 || cost.Deposit == nil || *cost.Deposit != 300 || cost.KnownCashRequired != 960 || cost.PaidNightly != 23.57 || cost.EffectiveNightly != 30 || resp.MonthlyAlternatives[0].BudgetStatus != "confirmed" {
		t.Fatalf("cost details incorrect: %+v", cost)
	}
	if cost.UpfrontPayment == nil || *cost.UpfrontPayment != 460 || cost.MoveInPayment == nil || *cost.MoveInPayment != 500 || cost.DuringStayPayment == nil || *cost.DuringStayPayment != 0 {
		t.Fatalf("payment stages lost in the shortlist: %+v", cost)
	}
	if other := resp.MonthlyAlternatives[1].Cost; other == nil || other.UpfrontPayment != nil || other.MoveInPayment != nil || other.DuringStayPayment != nil {
		t.Fatalf("unknown payment stages must be omitted: %+v", other)
	}
	args["monthly_verification_limit"] = 5
	resp = read()
	if calls.Load() != 5 || resp.MonthlyVerification.Errors != 1 || resp.MonthlyVerification.Unavailable != 1 || resp.MonthlyVerification.OverBudget != 1 {
		t.Fatalf("verification stats lost: %+v", resp.MonthlyVerification)
	}
	args["monthly_verification_limit"] = 0
	resp = read()
	if calls.Load() != 0 || len(resp.MonthlyAlternatives) != 2 || resp.MonthlyAlternatives[0].BudgetStatus != "provisional" {
		t.Fatalf("opt-out altered discovery: %+v", resp)
	}
	for _, bad := range []any{6, -1, 1.5, "2", nil, true} {
		args["monthly_verification_limit"] = bad
		if _, _, failed := callTool(t, s, "search_accommodations", args); !failed || calls.Load() != 0 {
			t.Fatalf("accepted invalid verification limit %v", bad)
		}
	}
}

func TestMonthlyCostTiersCoverageAndDeposit(t *testing.T) {
	opts := hotels.RentalDetailOptions{CheckIn: "2027-02-01", CheckOut: "2027-03-01", RequestedCheckOut: "2027-02-23"}
	facts := monthlyQuoteFixture(opts, 660)
	q := facts["stay_quote"].(map[string]any)
	facts["stay_price_verified"], facts["quote_status"] = false, "estimate"
	q["known_cost_total"] = 600.00
	q["published_mandatory_costs_known"] = true
	q["fees_included"], q["taxes_included"] = nil, nil
	facts["deposits"] = []map[string]any{{"currency": "USD", "amount": 200.0, "refundable": true}, {"currency": "USD", "amount": 100.0, "refundable": true}}
	facts["security_deposit"] = facts["deposits"].([]map[string]any)[0]
	cost := projectRentalCost(facts)
	if cost.Tier != "estimate" || cost.KnownTotal != 600 || cost.KnownCashRequired != 900 || cost.Deposit == nil || *cost.Deposit != 300 || cost.DepositRefundable == nil || !*cost.DepositRefundable || q["effective_nightly_price"] != nil {
		t.Fatalf("estimate promoted or deposit repeated: %+v %+v", cost, q)
	}
	q["published_mandatory_costs_known"] = false
	q["contract_start_date"], q["contract_end_date_inclusive"] = "2027-01-31", "2027-03-01"
	delete(facts, "deposits")
	facts["security_deposit"] = map[string]any{"amount": 60000.0, "amount_unit": "minor_currency_unit", "currency": "USD"}
	cost = projectRentalCost(facts)
	if cost.Tier != "incomplete" || cost.Deposit != nil || cost.PaidNights != 30 || cost.PaidNightly != 20 || cost.RequestedNights != 22 || cost.EffectiveNightly != 27.27 {
		t.Fatalf("incomplete costs or extra contract days lost: %+v", cost)
	}
	q["check_out"] = "2027-04-01"
	if c := projectRentalCost(facts); c.KnownTotal != 0 {
		t.Fatalf("promoted wrong dates: %+v", c)
	}
}

func TestMonthlyShortlistMultipleMonthsFXAndReferenceScope(t *testing.T) {
	old, oldConvert := rentalListingDetails, convertMonthlyCost
	t.Cleanup(func() { rentalListingDetails, convertMonthlyCost = old, oldConvert })
	need := models.AccommodationNeed{CheckIn: "2027-02-01", CheckOut: "2027-04-01", Adults: 2, Rooms: 1, Currency: "USD", MaxTotalPrice: 950}
	flat := testMonthlyComparison()
	flat.MonthlyOption = nil
	flat.HeadlineProvider = "wunderflats"
	flat.SourceRefs = []models.SourceRef{{Source: "wunderflats", ID: "1", URL: "https://wunderflats.com/en/furnished-apartment/x/1"}}
	other := flat
	other.HeadlineProvider = "anyplace"
	other.SourceRefs = []models.SourceRef{{Source: "anyplace", URL: "https://www.anyplace.com/listings/miami/flat-1"}}
	ctx, err := sources.With(context.Background(), []string{"wunderflats"})
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	rentalListingDetails = func(ctx context.Context, ref models.SourceRef, opts hotels.RentalDetailOptions) (map[string]any, error) {
		calls.Add(1)
		if opts.CheckOut != need.CheckOut || ref.Source != "wunderflats" {
			t.Errorf("wrong source or dates: %+v %+v", ref, opts)
		}
		facts := monthlyQuoteFixture(opts, 0)
		q := facts["stay_quote"].(map[string]any)
		facts["quote_status"], facts["stay_price_verified"] = "estimate", false
		q["currency"], q["known_cost_total"], q["published_mandatory_costs_known"] = "EUR", 800.0, true
		return facts, nil
	}
	for _, tc := range []struct {
		target              string
		converted           float64
		want, over, unknown int
	}{
		{"USD", 940, 1, 0, 1}, {"USD", 960, 0, 1, 1}, {"EUR", 800, 0, 0, 2},
	} {
		convertMonthlyCost = func(_ context.Context, amount float64, from, to string) (float64, string) {
			if amount != 800 || from != "EUR" || to != "USD" {
				t.Errorf("converted teaser or used wrong units: %v %v %v", amount, from, to)
			}
			return tc.converted, tc.target
		}
		calls.Store(0)
		discoveryNeed := need
		discoveryNeed.MaxTotalPrice = 0
		_, rows, _ := separateMonthlyAlternatives([]models.HotelResult{flat, flat, other}, discoveryNeed, need.Currency, 3)
		join := startMonthlyChecks(ctx, rows, need, hotels.HotelSearchOptions{}, 3)
		join()
		kept, _, stats := finishMonthlyChecks(rows, need, hotels.HotelSearchOptions{}, 3)
		if len(kept) != tc.want || stats.Checked != 1 || stats.OverBudget != tc.over || stats.BudgetUnknown != tc.unknown || calls.Load() != 1 {
			t.Fatalf("bad check count or budget: %+v %d %+v calls %d", tc, len(kept), stats, calls.Load())
		}
		if len(kept) > 0 && (kept[0].BudgetStatus != "provisional" || kept[0].Cost.Tier != "estimate" || kept[0].Cost.KnownTotal != 800 || kept[0].Cost.ComparableTotal != 940 || kept[0].Cost.PaidNights != 59) {
			t.Fatalf("multi-month costs incorrect: %+v", kept[0].Cost)
		}
	}
}

func TestMonthlyShortlistSurvivesLargeRejectedRoom(t *testing.T) {
	resp := accommodationSearchResponse{
		Offers:              []models.AccommodationOffer{{OfferID: "exact"}},
		MonthlyAlternatives: []monthlyAlternative{{Name: "Lease", Cost: &rentalCost{Tier: "confirmed", KnownTotal: 660}}},
		RejectedOffers:      []models.AccommodationOffer{{OfferID: "rejected", RoomName: strings.Repeat("x", replyBudget)}},
	}
	_, v, err := fitAccommodationReply(resp, "shortlist")
	if err != nil {
		t.Fatal(err)
	}
	got := v.(accommodationSearchResponse)
	if len(got.Offers) != 1 || len(got.MonthlyAlternatives) != 1 || len(got.RejectedOffers) != 0 || got.MonthlyAlternativesOmitted != 0 || got.BudgetOmitted != 1 {
		t.Fatal("a rejected room displaced a priced monthly rental")
	}
}

func TestRentalContractNightlyPrices(t *testing.T) {
	opts := hotels.RentalDetailOptions{CheckIn: "2027-03-05", CheckOut: "2027-03-25"}
	for _, tc := range []struct {
		in, out string
		nights  int
		price   float64
	}{
		{"2027-03-01", "2027-04-01", 31, 20},
		{"2027-02-10", "2027-03-24", 20, 31},
		{"2027-03-06", "2027-04-15", 20, 31},
		{"2027-02-30", "2027-04-15", 20, 31},
	} {
		facts := monthlyQuoteFixture(opts, 620)
		q := facts["stay_quote"].(map[string]any)
		q["contract_check_in"], q["contract_check_out"] = tc.in, tc.out
		c := projectRentalCost(facts)
		if c == nil || c.PaidNights != tc.nights || c.PaidNightly != tc.price ||
			c.RequestedNights != 20 || c.EffectiveNightly != 31 || c.KnownTotal != 620 ||
			q["paid_nights"] != tc.nights || q["paid_nightly_price"] != tc.price {
			t.Fatalf("contract %s to %s: %+v", tc.in, tc.out, c)
		}
	}
}
