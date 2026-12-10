package flights

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestPlanFaresUsesOneSearchPerStandaloneLeg(t *testing.T) {
	for _, ret := range []string{"", "2027-07-12"} {
		var out, in atomic.Int32
		opts := SearchOptions{Adults: 3, Currency: "GBP", ReturnDate: ret, Sources: []string{"ryanair"}}
		opts.SearchOverride = func(ctx context.Context, a, b, d string, o SearchOptions) (*models.FlightSearchResult, error) {
			if o.ReturnDate != "" || o.Adults != 3 || o.Currency != "GBP" || !o.NoHacks || skiplaggedOneWayDisabled(ctx) {
				t.Errorf("lost standalone options %+v", o)
			}
			if a == "STN" && b == "DUB" && d == "2027-07-09" {
				out.Add(1)
			} else if a == "DUB" && b == "STN" && d == ret {
				in.Add(1)
			} else {
				t.Errorf("unexpected leg %s %s %s", a, b, d)
			}
			return &models.FlightSearchResult{Success: true, Flights: []models.FlightResult{{Price: 50, Currency: "GBP"}}}, nil
		}
		fares := SearchPlanFares(context.Background(), DefaultClient(), "STN", "DUB", "2027-07-09", opts)
		if out.Load() != 1 || fares.Outbound == nil || fares.OutboundErr != nil || fares.InboundErr != nil || (ret != "" && (in.Load() != 1 || fares.Inbound == nil)) || (ret == "" && (in.Load() != 0 || fares.Inbound != nil)) {
			t.Fatalf("out=%d in=%d fares=%+v", out.Load(), in.Load(), fares)
		}
	}
}
