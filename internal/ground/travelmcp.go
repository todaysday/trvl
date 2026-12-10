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
