package hotels

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestRentalMissingLeaseBoundsDoNotAssertMatch(t *testing.T) {
	opts := RentalDetailOptions{CheckIn: "2027-03-01", CheckOut: "2027-04-01"}
	facts := map[string]any{}
	if !rentalLeaseLength(facts, opts, 0, 0, 0, 0) || facts["lease_length_matches_request"] != nil {
		t.Fatalf("missing bounds became a verified lease: %v", facts)
	}
	if !rentalLeaseLength(facts, opts, 5, 60, 0, 0) || facts["lease_length_matches_request"] != true {
		t.Fatalf("known lease bounds were ignored: %v", facts)
	}
	if rentalLeaseLength(facts, opts, 60, 0, 0, 0) || facts["lease_length_matches_request"] != false || facts["available"] != false {
		t.Fatalf("short lease was accepted: %v", facts)
	}
}

func TestRentalFlatioLengthBoundsAndGapException(t *testing.T) {
	ref := models.SourceRef{Source: "flatio", ID: "103880", URL: "https://www.flatio.com/rent/room/103880-lisbon"}
	for _, tc := range []struct {
		name                                 string
		nights, minimum, maximum, gapMinimum int
		gap                                  bool
		want                                 bool
	}{
		{"inclusive minimum boundary", 31, 32, 360, 0, false, true},
		{"below inclusive minimum", 31, 33, 360, 0, false, false},
		{"inclusive maximum boundary", 31, 5, 32, 0, false, true},
		{"above inclusive maximum", 31, 5, 31, 0, false, false},
		{"short gap is allowed", 4, 30, 360, 5, true, true},
		{"same dates outside gap", 4, 30, 360, 5, false, false},
		{"below gap minimum", 3, 30, 360, 5, true, false},
		{"gap minimum cannot exceed default", 31, 60, 360, 90, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ci, _ := time.Parse(time.DateOnly, "2027-03-01")
			co := ci.AddDate(0, 0, tc.nights)
			opts := RentalDetailOptions{CheckIn: ci.Format(time.DateOnly), CheckOut: co.Format(time.DateOnly), Adults: 1, Rooms: 1}
			days := map[string]any{}
			for day := ci; !day.After(co); day = day.AddDate(0, 0, 1) {
				days[day.Format(time.DateOnly)] = map[string]any{"available": true, "moveIn": true, "isGap": day.Equal(ci) && tc.gap}
			}
			calendar, _ := json.Marshal(map[string]any{"availabilityCalendar": days, "minRentDays": tc.minimum, "maxRentDays": tc.maximum, "minRentDaysGap": tc.gapMinimum})
			body := []byte(fmt.Sprintf(`<input id="dateFromInput" value="%s"><input id="dateToInput" value="%s">
<script type="application/ld+json">{"@type":["Room","Product"],"url":%q,"occupancy":{"maxValue":1},"offers":{"url":%q,"availability":"https://schema.org/InStock","priceCurrency":"EUR","priceSpecification":[{"@type":"CompoundPriceSpecification","name":"In total","price":772,"priceCurrency":"EUR"}]}}</script>
<script id="offerAvailabilityData">%s</script>`, opts.CheckIn, opts.CheckOut, ref.URL, ref.URL+"?from="+opts.CheckIn+"&to="+opts.CheckOut, calendar))
			facts := map[string]any{}
			rentalRequestedStay(facts, opts, opts.CheckOut)
			err := rentalFlatioQuote(facts, ref, body, opts)
			if err != nil || facts["lease_length_matches_request"] != tc.want || facts["available"] != tc.want || (facts["stay_quote"] != nil) != tc.want {
				t.Fatalf("published constraint lost: want=%v facts=%+v err=%v", tc.want, facts, err)
			}
		})
	}
}

func TestRentalFlatioMissingGapDayPreservesUnknownAndKnownBounds(t *testing.T) {
	ref := models.SourceRef{Source: "flatio", ID: "103880", URL: "https://www.flatio.com/rent/room/103880-lisbon"}
	for _, tc := range []struct {
		name            string
		nights, maximum int
		match           any
	}{
		{"possible short gap", 4, 360, nil},
		{"below both minima", 3, 360, false},
		{"maximum still applies", 4, 4, false},
		{"global minimum satisfied", 29, 360, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ci, _ := time.Parse(time.DateOnly, "2027-03-01")
			co := ci.AddDate(0, 0, tc.nights)
			opts := RentalDetailOptions{CheckIn: ci.Format(time.DateOnly), CheckOut: co.Format(time.DateOnly), Adults: 1, Rooms: 1}
			days := map[string]any{}
			// The requested start is missing; subsequent days cannot prove
			// whether this check-in qualifies for the shorter gap minimum.
			for day := ci.AddDate(0, 0, 1); !day.After(co); day = day.AddDate(0, 0, 1) {
				days[day.Format(time.DateOnly)] = map[string]any{"available": true, "moveIn": true, "isGap": false}
			}
			calendar, _ := json.Marshal(map[string]any{"availabilityCalendar": days, "minRentDays": 30, "maxRentDays": tc.maximum, "minRentDaysGap": 5})
			body := []byte(fmt.Sprintf(`<input id="dateFromInput" value="%s"><input id="dateToInput" value="%s">
<script type="application/ld+json">{"@type":["Room","Product"],"url":%q,"occupancy":{"maxValue":1},"offers":{"url":%q,"availability":"https://schema.org/InStock","priceCurrency":"EUR","priceSpecification":[{"@type":"CompoundPriceSpecification","name":"In total","price":772,"priceCurrency":"EUR"}]}}</script>
<script id="offerAvailabilityData">%s</script>`, opts.CheckIn, opts.CheckOut, ref.URL, ref.URL+"?from="+opts.CheckIn+"&to="+opts.CheckOut, calendar))
			facts := map[string]any{}
			rentalRequestedStay(facts, opts, opts.CheckOut)
			err := rentalFlatioQuote(facts, ref, body, opts)
			if err != nil || facts["lease_length_matches_request"] != tc.match || facts["effective_minimum_rental_days"] != nil {
				t.Fatalf("unknown gap eligibility became a known rule: facts=%v err=%v", facts, err)
			}
			if tc.match == false {
				if facts["available"] != false || facts["stay_quote"] != nil {
					t.Fatalf("known bounds were weakened: %v", facts)
				}
			} else if facts["available"] != nil || facts["availability_checked"] != false || facts["stay_quote"] == nil {
				t.Fatalf("incomplete calendar became an availability verdict or lost its dated price: %v", facts)
			}
		})
	}
}
