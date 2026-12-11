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
		if got != ref || opts.CheckIn != start || opts.CheckOut != leaseEnd || opts.Adults != 3 || opts.Rooms != 1 || opts.Infants != 1 || opts.Pets != 2 || !reflect.DeepEqual(opts.ChildrenAges, []int{8}) {
			t.Errorf("lost actual lease or party: %+v %+v", got, opts)
		}
		return map[string]any{"name": "Monthly flat", "availability_checked": true}, nil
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
		if argString(actual, "check_out") != leaseEnd {
			t.Fatalf("%s omitted the actual lease end: %+v", section, row)
		}
		getDetailsRequest(t, s, map[string]any{"detail_id": row["detail_id"]}, "ok")
		getDetailsRequest(t, s, map[string]any{"source_refs": row["source_refs"], "detail_params": actual}, "ok")
	}
	if called != 6 {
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
