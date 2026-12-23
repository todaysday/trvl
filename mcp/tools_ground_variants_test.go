package mcp

import (
	"github.com/MikkoParkkola/trvl/internal/models"
	"testing"
)

func TestGroundCappedResultsShowAvailableModesInOrder(t *testing.T) {
	rows := groundContractFixture(25)
	for i := range rows {
		rows[i].Type = "bus"
	}
	rows[23].Type = "train"
	rows[24].Type = "mixed"
	stubGroundRoutes(t, rows)
	got := callSearchGround(t, groundContractArgs)
	displayed := structuredRoutes(t, got)
	if len(displayed) != 20 || displayed[17]["booking_url"] != rows[17].BookingURL || displayed[18]["type"] != "train" || displayed[19]["type"] != "mixed" {
		t.Fatalf("mode coverage/order %+v", displayed)
	}
	hidden := got.structured["hidden_by_type"].(map[string]any)
	if len(hidden) != 1 || hidden["bus"] != float64(5) {
		t.Errorf("hidden counts %v", hidden)
	}
	capped := dropLowestRankedGroundRoute(capGroundRoutes(rows, 20))
	if len(capped) != 19 || capped[17].Type != "train" || capped[18].Type != "mixed" {
		t.Errorf("byte budget dropped only example %+v", capped)
	}
	single := (groundDisplayOptions{}).route(models.GroundRoute{Provider: "channel", Price: 10, Currency: "EUR", Sources: []models.PriceSource{{Seller: "agent", Provider: "channel", Price: 10, Currency: "EUR", Class: "first"}}})
	if len(single.Sources) != 1 || single.Sources[0].Seller != "agent" {
		t.Errorf("lost single offer %+v", single)
	}
}

func TestGroundExplicitOrderBeforeLimits(t *testing.T) {
	for _, order := range []string{"price", "fastest", "departure", "arrival"} {
		t.Run(order, func(t *testing.T) {
			rows := groundContractFixture(25)
			for i := range rows {
				rows[i].Type = "bus"
				rows[i].Price, rows[i].ComparablePrice = 100, 100
				rows[i].Duration = 150
				rows[i].Departure.Time = "2027-03-12T09:00:00"
				rows[i].Arrival.Time = "2027-03-12T11:30:00"
			}
			rows[23].Type = "train"
			rows[24].Price, rows[24].ComparablePrice = 5, 5
			rows[24].Duration = 20
			rows[24].Departure.Time = "2027-03-12T05:00:00+01:00"
			rows[24].Arrival.Time = "2027-03-12T05:20:00+01:00"
			stubGroundRoutes(t, rows)
			got := structuredRoutes(t, callSearchGround(t, withArgs(map[string]any{"sort": order})))
			if len(got) != 20 || got[0]["booking_url"] != rows[24].BookingURL || got[19]["booking_url"] != rows[18].BookingURL {
				t.Fatalf("explicit %s order lost top rows, count %d", order, len(got))
			}
		})
	}
}

func TestGroundExplicitOrderKeepsDirectionsAndMissingLast(t *testing.T) {
	rows := []models.GroundRoute{{Direction: "outbound"}, {Direction: "outbound", Duration: 45, Price: 1, Currency: "JPY"}, {Direction: "outbound", Duration: 12, ComparablePrice: 7}, {Direction: "inbound", Duration: 2, ComparablePrice: 1}}
	for _, order := range []string{"duration", "price"} {
		sortGroundDisplay(rows, order, "EUR")
		if rows[0].Duration != 12 || rows[1].Duration != 45 || rows[2].Duration != 0 || rows[3].Direction != "inbound" {
			t.Errorf("bad %s order", order)
		}
	}
}
