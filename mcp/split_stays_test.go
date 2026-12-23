package mcp

import (
	"context"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
)

func splitRoomFixture(id, source, in, out string, total float64) models.HotelResult {
	n, units := 2, 1
	link := "https://example.org/stay/" + id
	refs := []models.SourceRef{{ID: id, Source: source, URL: link}}
	room := models.Room{Name: "Double", Price: total, TotalPrice: total, Currency: "USD", CheckIn: in, CheckOut: out, PriceScope: "entire_party", PriceBasis: models.PriceBasisRoomTotal, PriceConfidence: models.PriceConfidenceRoomLevel, Adults: &n, Rooms: &units, MaxGuests: 2, Provider: source, Source: source, ProviderURL: link, SourceRefs: refs, TaxesFeesIncluded: mcpBoolPtr(true), CancellationPolicy: "60 days"}
	return models.HotelResult{Name: "Property " + id, HeadlineProvider: source, Price: total, Currency: "USD", Lat: 11.93, Lon: 121.93, BookingURL: link, SourceRefs: refs, RoomTypes: []models.Room{room}}
}

func splitBNBFixture(id, in, out string, total float64) models.HotelResult {
	h := splitRoomFixture(id, "openbnb", in, out, total)
	n, units := 2, 1
	h.RoomTypes = nil
	h.Sources = []models.PriceSource{{Provider: "openbnb", Adults: &n, Rooms: &units, Availability: "partial_stay", PriceScope: "entire_party", CheckIn: in, CheckOut: out, TotalPrice: total, PriceBasis: models.PriceBasisRoomTotal, Currency: "USD", SourceRefs: h.SourceRefs}}
	return h
}

func TestSplitStayEndToEnd(t *testing.T) {
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	stubDestination(t)
	stubHotelSearch(t, nil)
	var calls atomic.Int32
	const start, mid, end = "2027-01-01", "2027-01-14", "2027-01-29"
	searchHotelsFunc = func(_ context.Context, _ string, o hotels.HotelSearchOptions) (*models.HotelSearchResult, error) {
		calls.Add(1)
		if len(o.Sources) != 2 || o.Guests != 2 || o.Rooms != 1 {
			t.Errorf("lost original scope/party %+v", o)
		}
		id, source, price := "whole", "agoda", 1150.
		switch {
		case o.CheckIn == start && o.CheckOut == end:
		case o.CheckIn == start && o.CheckOut == mid:
			id, price = "first", 380
		case o.CheckIn == mid && o.CheckOut == end:
			id, source, price = "second", "booking", 490
		default:
			t.Errorf("unexpected dates %s...%s", o.CheckIn, o.CheckOut)
		}
		if id != "whole" && (o.MaxPages != 1 || o.Cursor != "" || o.DiscoverPartialStays || o.DateFlexibilityDays != 0) {
			t.Errorf("unbounded subsearch %+v", o)
		}
		h := splitRoomFixture(id, source, o.CheckIn, o.CheckOut, price)
		if id == "second" {
			h.Lat += 0.01
		}
		return &models.HotelSearchResult{Success: true, Count: 1, Hotels: []models.HotelResult{h}}, nil
	}
	args := map[string]any{"compact": false, "min_price": 0, "max_price": 10000, "location": "Boracay", "adults": 2, "rooms": 1, "check_in": start, "check_out": end, "currency": "USD", "sources": []string{"booking", "agoda"}}
	single := callGroundTool(t, "search_accommodations", args)
	if calls.Load() != 1 || single.structured["split_stays"] != nil || single.isError {
		t.Fatalf("default search changed %+v", single)
	}
	args = mergeArgs(args, map[string]any{"max_moves": 1, "exclude_move_dates": []string{"2027-01-15"}, "move_cost": 10, "max_move_distance_km": 2, "min_segment_nights": 10, "min_savings": 260})
	got := callGroundTool(t, "search_accommodations", args)
	if calls.Load() != 4 || got.isError || got.structured["split_stays"] == nil {
		t.Fatalf("missing combination %+v %s %+v", got.structured["split_stay_search"], got.errText, got.structured["offers"])
	}
	assertUnderPromise(t, got)
	row := got.structured["split_stays"].([]any)[0].(map[string]any)
	if row["total_price"] != float64(880) || row["savings"] != float64(270) || row["single_stay_total"] != float64(1150) || got.structured["count"] != float64(1) {
		t.Fatalf("incorrect full stay comparison %+v", row)
	}
	legs := row["segments"].([]any)
	for i, raw := range legs {
		leg := raw.(map[string]any)
		p := leg["detail_params"].(map[string]any)
		if leg["source"] != []string{"agoda", "booking"}[i] || p["check_in"] != leg["check_in"] || p["check_out"] != leg["check_out"] || p["adults"] != float64(2) || len(leg["source_refs"].([]any)) != 1 {
			t.Fatalf("wrong segment data %+v", leg)
		}
	}
}

func TestSplitStayPartialDiscoveryPreservesScope(t *testing.T) {
	n := models.AccommodationNeed{CheckIn: "2027-01-01", CheckOut: "2027-01-29", Adults: 2, Rooms: 1, Currency: "USD"}
	a, b := splitBNBFixture("1", n.CheckIn, "2027-01-09", 500), splitBNBFixture("2", "2027-01-09", n.CheckOut, 370)
	o := splitOptions{enabled: true, minNights: 7}
	rows := append(splitOpenBNB(a, n, hotels.HotelSearchOptions{}, true), splitOpenBNB(b, n, hotels.HotelSearchOptions{}, true)...)
	if o.pivot(n, rows) != "2027-01-09" {
		t.Fatal("ignored available boundary")
	}
	plans := o.pair(n, rows, 1150)
	if len(plans) != 1 || plans[0].KnownTotal != 870 || plans[0].TotalPrice != 0 || plans[0].Savings != nil || !slices.Contains(plans[0].Warnings, "move_cost_unknown") || !slices.Contains(plans[0].Warnings, "verify_segment_prices_and_mandatory_fees") {
		t.Fatalf("unsafe partial price %+v", plans)
	}
	rows[0].FeesIncluded = mcpBoolPtr(false)
	rows[0].TaxesAndFees = 60
	rows[1].FeesIncluded = mcpBoolPtr(true)
	rows[1].TaxesAndFees = 15
	if subtotal := o.pair(n, rows, 0)[0].StaySubtotal; subtotal != 930 {
		t.Fatalf("fees omitted or charged twice %v", subtotal)
	}
	o.minSavings = 50
	if len(o.pair(n, rows, 1150)) != 0 {
		t.Fatal("unconfirmed savings")
	}
	for _, change := range []func(*models.PriceSource){
		func(q *models.PriceSource) { q.PriceDerived = "total_price" },
		func(q *models.PriceSource) { q.PriceBasis = models.PriceBasisLeadIn },
		func(q *models.PriceSource) { q.Currency = "EUR" },
		func(q *models.PriceSource) { q.Adults = nil },
		func(q *models.PriceSource) { q.CheckIn = "2026-12-31" },
	} {
		altered := a.Clone()
		change(&altered.Sources[0])
		if len(splitOpenBNB(altered, n, hotels.HotelSearchOptions{}, true)) != 0 {
			t.Errorf("unsafe quote %+v", altered.Sources)
		}
	}
	o.minSavings = 0
	for _, change := range []func(*splitSegment){
		func(q *splitSegment) { q.CheckIn = "2027-01-10" },
		func(q *splitSegment) { q.CheckIn = "2027-01-08" },
		func(q *splitSegment) { q.SourceRefs = rows[0].SourceRefs },
		func(q *splitSegment) { q.Currency = "EUR" },
	} {
		altered := slices.Clone(rows)
		change(&altered[1])
		if len(o.pair(n, altered, 0)) != 0 {
			t.Fatalf("invalid segments %+v", altered)
		}
	}
	o.exclude = map[string]bool{"2027-01-09": true}
	if len(o.pair(n, rows, 0)) != 0 {
		t.Fatal("forbidden move day")
	}
	o.exclude = nil
	o.maxDistance = 1
	rows[1].hotel = nil
	if len(o.pair(n, rows, 0)) != 0 {
		t.Fatal("unknown distance accepted")
	}
}

func TestSplitStayRequirementsAndReplyLimit(t *testing.T) {
	for _, args := range []map[string]any{{"max_moves": 1.5}, {"max_moves": 2}, {"min_segment_nights": 0}, {"move_cost": -1}, {"exclude_move_dates": []string{"2027-02-30"}}, {"max_moves": 1, "reverify_only": true}} {
		if _, err := parseSplitOptions(args); err == nil {
			t.Fatalf("accepted %+v", args)
		}
	}
	n := models.AccommodationNeed{CheckIn: "2027-01-01", CheckOut: "2027-02-01", Currency: "USD"}
	c := &rentalCost{Tier: "confirmed", Currency: "USD", KnownTotal: 820, PaidNights: 31, RequestedCheckOut: n.CheckOut, RentalCheckOut: n.CheckOut}
	monthly := []monthlyAlternative{{Cost: c}}
	if splitBaseline(nil, monthly, n, hotels.HotelSearchOptions{}) != 820 {
		t.Fatal("lost confirmed baseline")
	}
	c.PaidNights = 32
	if splitBaseline(nil, monthly, n, hotels.HotelSearchOptions{}) != 0 {
		t.Fatal("overlapping lease accepted")
	}
	resp := accommodationSearchResponse{SplitStaySearch: &splitStaySearch{Eligible: 1}, SplitStays: []splitStay{{Segments: [2]splitSegment{{Name: strings.Repeat("a", 60000)}, {Name: "B"}}}}}
	if len(fullAccommodationPage(t, resp).SplitStays) != 1 {
		t.Fatal("lost split pair within full JSON budget")
	}
}

func TestSplitSegmentRequiresNightlyBudgetAfterRoomVerification(t *testing.T) {
	orig := searchHotelsFunc
	t.Cleanup(func() { searchHotelsFunc = orig })
	searchHotelsFunc = func(_ context.Context, _ string, _ hotels.HotelSearchOptions) (*models.HotelSearchResult, error) {
		h := splitRoomFixture("budget", "booking", "2027-01-01", "2027-01-05", 404)
		return &models.HotelSearchResult{Success: true, Hotels: []models.HotelResult{h}}, nil
	}
	req := hotelSearchRequest{Location: "test", CheckIn: "2027-01-01", CheckOut: "2027-01-05", Options: hotels.HotelSearchOptions{
		Currency: "USD", MinPrice: 50, MaxPrice: 100, SeparateUnverified: true,
	}}
	need := models.AccommodationNeed{CheckIn: req.CheckIn, CheckOut: req.CheckOut, Adults: 2, Rooms: 1, Currency: "USD"}
	rows, incomplete := searchSplitSegment(context.Background(), req, need, 0)
	if incomplete || len(rows) != 0 {
		t.Fatalf("over-budget room quote retained: incomplete=%v rows=%+v", incomplete, rows)
	}
}
