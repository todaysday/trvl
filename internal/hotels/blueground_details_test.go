package hotels

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestBluegroundRentalPageFacts(t *testing.T) {
	data, err := os.ReadFile("testdata/blueground_detail_ath327.html")
	if err != nil {
		t.Fatal(err)
	}
	ref := models.SourceRef{Source: "blueground", ID: "327", URL: bluegroundDetailURL("p/furnished-apartments/ath-327")}
	facts, err := parseRentalPage(ref, data)
	if err != nil {
		t.Fatal(err)
	}
	if facts["name"] != "Evinou III" || facts["numberOfBedrooms"] != 2 || facts["petsAllowed"] != false ||
		facts["smokingAllowed"] != true || facts["min_stay_months"] != 2 || facts["availability_checked"] != false ||
		facts["stay_price_verified"] != false || facts["bookingCalendar"] != nil {
		t.Fatalf("unexpected listing facts: %+v", facts)
	}
	if desc := rentalText(facts["description"]); desc == "" || strings.Contains(desc, "<p>") {
		t.Fatalf("expected a plain-text introduction, got %q", desc)
	}
	photos, _ := facts["photos"].([]string)
	if len(photos) < 13 {
		t.Fatalf("only %d gallery links for 13 photos", len(photos))
	}
	amenities, _ := facts["property_amenities"].([]string)
	if !slices.Contains(amenities, "washerUnit") || !slices.Contains(amenities, "elevatorInTheBuilding") ||
		slices.Contains(amenities, "pool") || slices.Contains(amenities, "petsAllowed") {
		t.Fatalf("included missing amenities or dropped present ones: %v", amenities)
	}
}

func TestBluegroundFactsRequireMatchingProperty(t *testing.T) {
	const page = `<script>Blueground.pageData = {
        property: {"code":"1054988P","path":"p/furnished-apartments/ber-1054988p","maxGuestCount":4,
        "lowestRent":{"amount":3082,"currency":"EUR"},"bookingCalendar":{"hasMultipleMinStays":true,"options":[{"minStayMonths":3}]}},
        other: {"lowestRent":{"amount":10,"currency":"EUR"}}
    }</script>`
	ref := models.SourceRef{Source: "blueground", ID: "1054988P", URL: bluegroundDetailURL("p/furnished-apartments/ber-1054988p")}
	facts, err := parseRentalPage(ref, []byte(page))
	if err != nil {
		t.Fatal(err)
	}
	price, _ := facts["lowest_monthly_rent"].(map[string]any)
	if price["amount"] != float64(3082) || facts["max_guest_count"] != 4 || facts["min_stay_months"] != nil {
		t.Fatalf("unexpected listing facts %+v", facts)
	}
	for _, other := range []string{strings.Replace(page, "1054988P", "21", 1), strings.Replace(page, "ber-", "ath-", 1)} {
		if _, err := parseRentalPage(ref, []byte(other)); err == nil {
			t.Fatal("accepted facts from a different apartment")
		}
	}
}
