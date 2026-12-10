package trip

import (
	"github.com/MikkoParkkola/trvl/internal/models"
	"testing"
)

func TestPlanFaresExcludeMissingPricesBeforeCap(t *testing.T) {
	rows := []models.FlightResult{{FareType: models.FareRoundTrip}, {FareType: models.FareRoundTrip, Price: 70, Currency: "USD"}, {FareType: models.FareRoundTrip, Price: 25, Currency: "USD"}}
	for _, extract := range []func([]models.FlightResult, int) []PlanFlight{extractTopFlights, extractTopRoundTripFares} {
		if got := extract(rows, 1); len(got) != 1 || got[0].Price != 25 {
			t.Errorf("cheapest missing: %+v", got)
		}
	}
}
