package ground

import (
	"context"
	"sync"
	"time"

	"github.com/MikkoParkkola/trvl/internal/travelmcp"
)

func launchBridgeGround(ctx context.Context, wg *sync.WaitGroup, results chan<- providerResult, from, to, date string, opts SearchOptions) {
	if len(opts.Sources) == 0 && len(opts.Providers) == 0 && !travelmcp.Enabled("virail") {
		return
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		rows, status := travelmcp.SearchGround(ctx, "virail", travelmcp.GroundRequest{
			From: from, To: to, Date: date, Currency: opts.Currency, Adults: opts.Adults, Type: opts.Type,
		})
		results <- providerResult{name: "virail", routes: rows, status: &status}
	}()
}

func launchTwelveGo(ctx context.Context, wg *sync.WaitGroup, results chan<- providerResult, from, to, date string, opts SearchOptions) {
	if len(opts.Sources) == 0 && len(opts.Providers) == 0 && !travelmcp.Enabled("12go") {
		return
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		rows, status := travelmcp.SearchGround(ctx, "12go", travelmcp.GroundRequest{
			From: from, To: to, Date: date, Currency: opts.Currency, Adults: opts.Adults, Type: opts.Type,
		})
		results <- providerResult{name: "12go", routes: rows, status: &status}
	}()
}

type flixLocationsKey struct{}
type flixLocations struct {
	names sync.Map // normalized city query -> once-only lookup
	byID  sync.Map // provider ID -> city from a completed lookup
}

// WithLocationCache reuses location resolutions between searches in one
// request, including simultaneous outbound and inbound legs. No fares are
// cached here and the two providers' IDs are deliberately independent.
func WithLocationCache(ctx context.Context) context.Context {
	if ctx.Value(flixLocationsKey{}) != nil {
		return ctx
	}
	ctx = travelmcp.WithTwelveGoLocations(travelmcp.WithRequestCache(ctx))
	return context.WithValue(ctx, flixLocationsKey{}, new(flixLocations))
}
