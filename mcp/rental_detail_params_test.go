package mcp

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

func TestMonthlyDetailsKeepLeaseDatesCachedAndStateless(t *testing.T) {
	t.Setenv(smartToolModeEnv, "core")
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	old := rentalListingDetails
	t.Cleanup(func() { rentalListingDetails = old })
	start := futureDateAfter(90)
	ci, _ := time.Parse(time.DateOnly, start)
	original := ci.AddDate(0, 0, 22).Format(time.DateOnly)
	leaseEnd := hotels.MonthlyRentalCheckOut(start)
	ref := models.SourceRef{Source: "flatio", ID: "125151", URL: "https://www.flatio.com/rent/apartment/125151-lisbon"}
	s := NewServer()
	called := 0
	rentalListingDetails = func(_ context.Context, got models.SourceRef, opts hotels.RentalDetailOptions) (map[string]any, error) {
		called++
		if got != ref || opts.CheckIn != start || opts.RequestedCheckOut != original || opts.CheckOut != leaseEnd || opts.Adults != 3 || opts.Rooms != 1 || opts.Infants != 1 || opts.Pets != 2 || !reflect.DeepEqual(opts.ChildrenAges, []int{8}) {
			t.Errorf("lost actual lease or party: %+v %+v", got, opts)
		}
		return monthlyQuoteFixture(opts, 660), nil
	}
	for _, section := range []string{"hotels", "candidates", "monthly_alternatives"} {
		params := map[string]any{"category": "hotels", "check_in": start, "check_out": original, "adults": 3, "rooms": 1, "children_ages": []int{8}, "infants": 1, "pets": 2}
		capture := searchCapture{server: s, category: sources.Hotels, stay: params}
		row := map[string]any{"name": "Monthly flat", "hotel_id": ref.ID, "source_refs": []models.SourceRef{ref}, "monthly_option": &models.MonthlyRentOption{RentalCheckOut: leaseEnd}}
		_, annotated := capture.annotate(pointerContentBlocks("One monthly rental"), map[string]any{section: []any{row}})
		body := annotated.(map[string]any)
		if argString(params, "check_out") != original || argString(body["detail_params"].(map[string]any), "check_out") != original {
			t.Fatalf("%s changed the original trip", section)
		}
		row = body[section].([]any)[0].(map[string]any)
		actual := row["detail_params"].(map[string]any)
		if argString(actual, "check_out") != leaseEnd || argString(actual, "requested_check_out") != original || argString(actual, "rental_check_out") != leaseEnd {
			t.Fatalf("%s omitted the actual lease end: %+v", section, row)
		}
		for _, args := range []map[string]any{{"detail_id": row["detail_id"]}, {"source_refs": row["source_refs"], "detail_params": actual}, mergeArgs(actual, map[string]any{"source_refs": row["source_refs"]})} {
			result := getDetailsRequest(t, s, args, "ok")
			detail := result["results"].([]any)[0].(map[string]any)["details"].(map[string]any)
			cost := detail["cost"].(map[string]any)
			quote := detail["stay_quote"].(map[string]any)
			for _, item := range []map[string]any{cost, quote} {
				if item["requested_check_out"] != original || item["rental_check_out"] != leaseEnd || argInt(item, "requested_nights", 0) != 22 || argInt(item, "paid_nights", 0) != stayNights(start, leaseEnd) || argFloat(item, "effective_nightly_price", 0) != 30 {
					t.Fatalf("lost comparison in %s: %+v", section, item)
				}
			}
		}
	}
	if called != 9 {
		t.Fatalf("expected one direct lookup per cached/stateless request, got %d", called)
	}
}

func TestMonthlyDetailsPreserveExplicitRowDates(t *testing.T) {
	actual := map[string]any{"check_in": "2027-03-03", "check_out": "2027-03-20", "adults": 1}
	row := map[string]any{"detail_params": actual, "monthly_option": map[string]any{"rental_check_out": "2027-04-01"}}
	body := map[string]any{"hotels": []any{row}}
	attachMonthlyDetailParams(body, map[string]any{"check_in": "2027-03-01", "check_out": "2027-03-23"})
	if !reflect.DeepEqual(row["detail_params"], actual) {
		t.Fatalf("overwrote a provider-specific date context: %+v", row)
	}
}

func TestMonthlyDateOverrideClearsEarlierComparison(t *testing.T) {
	t.Setenv(smartToolModeEnv, "core")
	old := rentalListingDetails
	t.Cleanup(func() { rentalListingDetails = old })
	start := futureDateAfter(90)
	leaseEnd := hotels.MonthlyRentalCheckOut(start)
	newEnd := futureDateAfter(135)
	rentalListingDetails = func(_ context.Context, _ models.SourceRef, opts hotels.RentalDetailOptions) (map[string]any, error) {
		if opts.CheckOut != newEnd || opts.RequestedCheckOut != "" {
			t.Errorf("stale comparison: %+v", opts)
		}
		return monthlyQuoteFixture(opts, 660), nil
	}
	ref := models.SourceRef{Source: "flatio", URL: "https://www.flatio.com/rent/apartment/125151-lisbon"}
	params := map[string]any{"check_in": start, "check_out": leaseEnd, "rental_check_out": leaseEnd, "requested_check_out": futureDateAfter(112)}
	out := getDetailsRequest(t, NewServer(), map[string]any{"source_ref": ref, "detail_params": params, "check_out": newEnd}, "ok")
	updated := out["detail_params"].(map[string]any)
	if updated["rental_check_out"] != nil || updated["requested_check_out"] != nil || updated["check_out"] != newEnd {
		t.Fatalf("stale dates: %+v", updated)
	}
}

func TestMonthlyReserveForExtendedOrUnpricedRows(t *testing.T) {
	flat := testMonthlyComparison()
	missing := models.HotelResult{PriceBasis: models.PriceBasisMonthly}
	for _, response := range []any{
		hotelSearchResponse{HotelSearchResult: &models.HotelSearchResult{Hotels: []models.HotelResult{{Name: "A"}, flat, missing}}},
		hotelDetailsSearchResponse{Hotels: []hotelWithDetails{{HotelResult: flat}, {HotelResult: missing}}},
		accommodationSearchResponse{MonthlyAlternatives: []monthlyAlternative{{MonthlyOption: flat.MonthlyOption}, {PriceUnavailable: true}}},
	} {
		if got := monthlyReplySpace(response); got != 360 {
			t.Fatalf("%T missed date context: %d", response, got)
		}
	}
}
