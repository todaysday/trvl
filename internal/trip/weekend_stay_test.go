package trip

import (
	"github.com/MikkoParkkola/trvl/internal/models"
	"testing"
)

func TestWeekendStayUsesRequestedDuration(t *testing.T) {
	for _, tc := range []struct {
		n    int
		want string
	}{{1, "2027-01-02"}, {2, "2027-01-03"}, {3, "2027-01-04"}, {31, "2027-02-01"}} {
		start, end, _, err := parseMonth("2027-01", tc.n)
		if err != nil || start != "2027-01-01" || end != tc.want {
			t.Fatalf("duration %d gave %q to %q: %v", tc.n, start, end, err)
		}
	}
}

func TestWeekendStayKeepsMarketCurrency(t *testing.T) {
	destinations := []models.ExploreDestination{{AirportCode: "MNL", Price: 90}, {AirportCode: "HEL", Price: 15}}
	hotels := map[int]*weekendHotelResult{0: {currency: "USD", perNight: 30, total: 90}, 1: {currency: "EUR", perNight: 1, total: 3}}
	rows := assembleWeekendResults(destinations, hotels, 180, "USD")
	if len(rows) != 1 || rows[0].AirportCode != "MNL" || rows[0].Total != 180 || rows[0].HotelNightlyPrice != 30 || rows[0].HotelPrice != 90 || rows[0].Currency != "USD" {
		t.Fatalf("wrong stay or mixed currencies: %+v", rows)
	}
	if len(assembleWeekendResults(destinations, hotels, 0, "")) != 0 {
		t.Fatal("combined unknown currency")
	}
}
