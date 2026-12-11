package hotels

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
)

// Opt in explicitly; ordinary tests never contact a rental website. These
// are public property reads, with no booking or user-account operations.
func TestRentalDetailsLive(t *testing.T) {
	if os.Getenv("TRVL_LIVE_RENTAL_DETAILS") != "1" {
		t.Skip("set TRVL_LIVE_RENTAL_DETAILS=1 to check public property contracts")
	}
	for _, tc := range []struct{ source, id, link, in, out string }{
		{"anyplace", "11717", "https://www.anyplace.com/listings/san-francisco/mission-bay-1-br-w-office-11717", "2027-03-01", "2027-04-01"},
		{"landing", "landing-1416687", "https://www.hellolanding.com/homes/apartment-in-salado-tx-waters-edge-2308", "2027-04-01", "2027-05-01"},
		{"flatio", "103880", "https://www.flatio.com/rent/room/103880-lisbon", "2027-03-01", "2027-04-01"},
		{"blueground", "1054988P", "https://www.theblueground.com/p/furnished-apartments/ber-1054988p", "2027-03-01", "2027-06-01"},
		{"housinganywhere", "ut1110548", "https://housinganywhere.com/room/ut1110548/de/Berlin/rognitzstra-e", "2027-03-01", "2027-04-01"},
		{"uniplaces", "157172", "https://www.uniplaces.com/accommodation/lisbon/157172", "2027-03-01", "2027-08-01"},
		{"wunderflats", "5f7cd8abd18aef00060f1644", "https://wunderflats.com/en/furnished-apartment/x/5f7cd8abd18aef00060f1644", "2027-03-01", "2027-06-01"},
		{"wunderflats", "65cc89b38649b460f6427ec2", "https://wunderflats.com/en/furnished-apartment/x/65cc89b38649b460f6427ec2", "2027-03-01", "2027-09-01"},
		{"spotahome", "1763151", "https://www.spotahome.com/lisbon/for-rent:apartments/1763151", "2027-03-01", "2027-04-01"},
	} {
		t.Run(tc.source, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
			defer cancel()
			facts, err := RentalListingDetailsForStay(ctx, models.SourceRef{Source: tc.source, ID: tc.id, URL: tc.link}, RentalDetailOptions{CheckIn: tc.in, CheckOut: tc.out, Adults: 1, Rooms: 1})
			if err != nil {
				t.Fatal(err)
			}
			if facts["terms_error"] != nil || facts["quote_error"] != nil || facts["quote_status"] == "error" {
				t.Fatalf("public property returned an adapter error: terms=%v quote=%v", facts["terms_error"], facts["quote_error"])
			}
			if RentalQuoteSupported(tc.source) && facts["available"] != false && facts["stay_price_verified"] != true {
				t.Fatalf("available sample supplied no verifiable dated price: status=%v", facts["quote_status"])
			}
			if RentalEstimateSupported(tc.source) && facts["available"] != false {
				if facts["listing_scope"] == "group" {
					if facts["quote_status"] != "unsupported" || facts["quote_notice"] == nil || facts["stay_quote"] != nil {
						t.Fatalf("ambiguous group supplied a unit price: %+v", facts)
					}
				} else if facts["quote_status"] != "estimate" || facts["stay_price_verified"] != false || rentalNumber(rentalPath(facts, "stay_quote")["known_cost_total"]) <= 0 || rentalPath(facts, "stay_quote")["total_price"] != nil {
					t.Fatalf("source estimate missing or promoted to a verified total: %+v", facts)
				}
			}
			brief := map[string]any{}
			for _, key := range []string{"name", "listing_scope", "availability_checked", "available", "calendar_matches_request", "room_occupancy_verified", "quote_status", "quote_error", "terms_error", "stay_price_verified", "stay_quote"} {
				if value := facts[key]; value != nil {
					brief[key] = value
				}
			}
			brief["has_lease_terms"] = facts["lease_terms"] != nil
			brief["has_photos"] = facts["photos"] != nil
			encoded, _ := json.Marshal(brief)
			t.Log(string(encoded))
		})
	}
}
