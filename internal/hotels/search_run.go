package hotels

import (
	"context"
	"fmt"
	"strings"

	"github.com/MikkoParkkola/trvl/internal/batchexec"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

// hotelSearchRun is what one shared search run hands every caller: the result
// and the run's Google events, frozen once the run returns (#826).
type hotelSearchRun struct {
	result *models.HotelSearchResult
	call   googleCall
}

// searchHotelsCall is SearchHotelsWithClient that also returns the run's
// Google events, for the single-hotel lookups that decide a Google outcome.
func searchHotelsCall(ctx context.Context, client *batchexec.Client, location string, opts HotelSearchOptions) (*models.HotelSearchResult, googleCall, error) {
	var sourceErr error
	ctx, opts.Sources, sourceErr = sources.Bind(ctx, opts.Sources, sources.Hotels)
	if sourceErr != nil {
		return nil, googleCall{}, sourceErr
	}
	// Every provider gets the English city name; only the Google fetch swaps
	// in the local form Google resolves (see googleLocation in searchHotelsCore).
	location = englishHotelCity(location)
	if opts.CheckIn == "" || opts.CheckOut == "" {
		return nil, googleCall{}, fmt.Errorf("check-in and check-out dates are required")
	}
	if opts.Guests <= 0 {
		opts.Guests = 2
	}
	if opts.Currency == "" {
		opts.Currency = sources.RequestCurrency(ctx)
	}
	if opts.Currency == "" {
		opts.Currency = "USD" // Google's default when no currency specified
	} else {
		opts.Currency = strings.ToUpper(opts.Currency)
	}

	// Validate dates.
	if _, err := parseDateArray(opts.CheckIn); err != nil {
		return nil, googleCall{}, fmt.Errorf("parse check-in date: %w", err)
	}
	if _, err := parseDateArray(opts.CheckOut); err != nil {
		return nil, googleCall{}, fmt.Errorf("parse check-out date: %w", err)
	}

	key := hotelRunKey(ctx, client, location, opts)
	run, err := doHotelSearchRun(ctx, key, func(sharedCtx context.Context) (hotelSearchRun, error) {
		var call googleCall // written only by this run's goroutine
		res, err := searchHotelsCore(sharedCtx, client, location, opts, &call)
		return hotelSearchRun{result: res, call: call}, err
	})
	rememberGoogleListRefusal(ctx, run.call.refusal())
	return run.result, run.call, err
}

func hotelRunKey(ctx context.Context, client *batchexec.Client, location string, opts HotelSearchOptions) string {
	// Different clients, freshness constraints and verification calls must
	// never share a cached search or weaken a caller's explicit refresh.
	policy := googleListPolicy(ctx, opts)
	return fmt.Sprintf("%p|%t|%t|%d|%s", client, client.CacheEnabled(), policy.ForceRefresh, policy.MaxAge, hotelSearchKey(location, opts))
}

func doHotelSearchSingleflight(ctx context.Context, key string, fn func(context.Context) (*models.HotelSearchResult, error)) (*models.HotelSearchResult, error) {
	run, err := doHotelSearchRun(ctx, key, func(sharedCtx context.Context) (hotelSearchRun, error) {
		res, err := fn(sharedCtx)
		return hotelSearchRun{result: res}, err
	})
	return run.result, err
}

// hotelSearchRegistered, when set by a test, runs after a caller has joined or
// started a shared run, so a test can release the run only once every caller
// is in it. Nil in production.
var hotelSearchRegistered func()

func doHotelSearchRun(ctx context.Context, key string, fn func(context.Context) (hotelSearchRun, error)) (hotelSearchRun, error) {
	value, err := hotelGroup.DoContext(ctx, key, sharedHotelSearchTimeout, hotelSearchRegistered, func(sharedCtx context.Context) (any, error) {
		return fn(sharedCtx)
	})
	return sharedHotelRun(value, err)
}

// sharedHotelRun gives each caller its own copy of a shared run: a cloned
// result it may mutate and its own slice of the frozen Google events.
func sharedHotelRun(v any, err error) (hotelSearchRun, error) {
	run, ok := v.(hotelSearchRun)
	if !ok {
		res, rerr := sharedHotelResult(v, err)
		return hotelSearchRun{result: res}, rerr
	}
	out := hotelSearchRun{call: run.call.clone()}
	if run.result != nil {
		out.result = cloneHotelSearchResult(run.result)
	}
	return out, err
}
