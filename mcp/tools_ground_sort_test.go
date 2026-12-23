package mcp

import (
	"slices"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestGroundSortZonedInstants(t *testing.T) {
	// NS and Transitous, Brussels to Amsterdam. At 08:13 UTC it is
	// already 09:13 in Brussels, after the 08:49 NS departure.
	for _, order := range []string{"departure", "arrival"} {
		t.Run(order, func(t *testing.T) {
			times := []string{
				"2027-02-09T08:49:00+0100",
				"2027-02-09T08:13:00Z",
				"2027-02-09T09:13:00+01:00",
				"2027-02-09T02:43:00.125-0530",
				"2027-02-10T00:01+10:00",
				"2027-02-09T15:30:00Z",
			}
			rows := make([]models.GroundRoute, 0, len(times))
			for _, i := range []int{5, 1, 4, 3, 2, 0} {
				stop := models.GroundStop{Time: times[i]}
				row := models.GroundRoute{}
				if order == "departure" {
					row.Departure = stop
				} else {
					row.Arrival = stop
				}
				rows = append(rows, row)
			}
			sortGroundDisplay(rows, order, "USD")
			for i, r := range rows {
				value := r.Departure.Time
				if order == "arrival" {
					value = r.Arrival.Time
				}
				if value != times[i] {
					t.Fatalf("row %d: got %q, want %q", i, value, times[i])
				}
			}
		})
	}
}

func TestGroundSortLocalTimes(t *testing.T) {
	// Comparing by wall clock if either side lacks a zone, but by instant
	// otherwise, would yield a cycle for these three times.
	a, b, c := "2027-02-09T08:49:00+0100", "2027-02-09T08:13:00Z", "2027-02-09 08:30"
	for _, permutation := range [][]string{{a, b, c}, {a, c, b}, {b, a, c}, {b, c, a}, {c, a, b}, {c, b, a}} {
		rows := []models.GroundRoute{{Direction: "outbound", Departure: models.GroundStop{Time: "Feb 09"}}, {Direction: "inbound", Departure: models.GroundStop{Time: "2027-02-09 01:00"}}}
		for _, clock := range permutation {
			rows = append(rows, models.GroundRoute{Direction: "outbound", Departure: models.GroundStop{Time: clock}})
		}
		rows = append(rows, models.GroundRoute{Direction: "outbound", Departure: models.GroundStop{Time: b}, Provider: "duplicate"})
		sortGroundDisplay(rows, "departure", "USD")
		var got []string
		for _, r := range rows {
			got = append(got, r.Departure.Time)
		}
		if !slices.Equal(got, []string{a, b, b, c, "Feb 09", "2027-02-09 01:00"}) || rows[2].Provider != "duplicate" {
			t.Fatalf("permutation %v produced %+v", permutation, got)
		}
	}
}

func TestGroundPriceTiesUseIdentityAndSource(t *testing.T) {
	rows := []models.GroundRoute{
		{Price: 10, Currency: "EUR", Provider: "z", SourceRefs: []models.SourceRef{{ID: "b"}}},
		{Price: 10, Currency: "EUR", Provider: "z", SourceRefs: []models.SourceRef{{ID: "a"}}},
		{Price: 10, Currency: "EUR", Provider: "a", SourceRefs: []models.SourceRef{{ID: "a"}}},
	}
	sortGroundDisplay(rows, "price", "EUR")
	if rows[0].Provider != "a" || rows[1].SourceRefs[0].ID != "a" || rows[2].SourceRefs[0].ID != "b" {
		t.Fatalf("unexpected tie order: %+v", rows)
	}
}
