package hotels

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/MikkoParkkola/trvl/internal/batchexec"
	"github.com/MikkoParkkola/trvl/internal/detailcache"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

// Cache a parsed Google page before merging it with other providers. Each read
// decodes an independent copy so reranking cannot mutate the cached evidence.
// Property verification and room/partner lookups never consult this cache.
type cachedGooglePage struct {
	Observed          time.Time
	RPC               bool
	Page              parseResult
	SupplementRefused bool `json:"supplement_refused,omitempty"`
}

func googleListPolicy(ctx context.Context, opts HotelSearchOptions) detailcache.PricePolicy {
	policy := detailcache.PricePolicyFrom(ctx)
	policy.ForceRefresh = policy.ForceRefresh || opts.ForceRefresh
	policy.MaxAge = min(policy.MaxAge, batchexec.HotelCacheTTL)
	if opts.MaxPriceAge != nil {
		age := min(max(*opts.MaxPriceAge, 0), int(batchexec.HotelCacheTTL/time.Second))
		policy.MaxAge = min(policy.MaxAge, time.Duration(age)*time.Second)
	}
	return policy
}

func googlePageKey(query string, opts HotelSearchOptions, offset int, order string) string {
	// A forced refresh replaces the ordinary entry for this exact search.
	opts.ForceRefresh, opts.MaxPriceAge = false, nil
	// Cached pages predate the direct HTML card layout. RPC pages can
	// also contain estimates from the same HTML.
	return fmt.Sprintf("ts2|%d|%s|%s", offset, order, hotelSearchKey(query, opts))
}

func fetchGoogleHotelPage(ctx context.Context, client *batchexec.Client, query string, opts HotelSearchOptions, offset int, order string) (parseResult, error) {
	if err := ctx.Err(); err != nil {
		return parseResult{}, err
	}
	if err := sources.Require(ctx, "google_hotels"); err != nil {
		return parseResult{}, err
	}
	cache := client.CacheEnabled() && !opts.googleLookup && opts.Scope != SearchScopeProperty && opts.propertyQuery == ""
	var key string
	if cache {
		key = googlePageKey(query, opts, offset, order)
		if hit := cachedGoogleList(ctx, client, key, opts); hit.cached {
			return hit, nil
		}
	}

	if err := googleListRefusal(ctx); err != nil {
		return parseResult{}, err
	}
	var page parseResult
	var err error
	if GoogleRPCSearch(opts) {
		page, err = googleRPCSearchPage(ctx, client, query, opts)
		page.rpc = true
		if errors.Is(err, errGoogleRPCShape) && !needsGoogleRPC(opts) && ctx.Err() == nil {
			failure := err
			page, err = fetchHotelPageFull(ctx, client, query, opts, offset, order)
			page.fallbackErr = failure
		}
	} else {
		page, err = fetchHotelPageFull(ctx, client, query, opts, offset, order)
	}
	if err != nil || len(page.Hotels) == 0 {
		return page, err
	}
	if err := ctx.Err(); err != nil {
		return parseResult{}, err
	}

	stampGoogleList(&page)
	if offset == 0 {
		supplementGoogleList(ctx, client, query, opts, order, &page)
	}
	if err := ctx.Err(); err != nil {
		return parseResult{}, err
	}
	if cache {
		saveGoogleList(client, key, page)
	}
	return page, nil
}

func cachedGoogleList(ctx context.Context, client *batchexec.Client, key string, opts HotelSearchOptions) parseResult {
	policy := googleListPolicy(ctx, opts)
	if policy.ForceRefresh || policy.MaxAge <= 0 {
		return parseResult{}
	}
	data, ok := client.CachedHotelPage(key)
	var hit cachedGooglePage
	if !ok || json.Unmarshal(data, &hit) != nil || !policy.Fresh(hit.Observed, time.Now()) || len(hit.Page.Hotels) == 0 {
		return parseResult{}
	}
	hit.Page.cached, hit.Page.rpc = true, hit.RPC
	// Cached rows are still usable, but not complete while the refused
	// supplement is cooling down. This read is not a live provider event.
	if hit.SupplementRefused && !client.GoogleHotelsCooldownUntil().IsZero() {
		hit.Page.supplementErr = batchexec.ErrRefused
	}
	for i := range hit.Page.Hotels {
		for j := range hit.Page.Hotels[i].Sources {
			q := &hit.Page.Hotels[i].Sources[j]
			if !slices.Contains(q.Warnings, models.PriceWarningCachedSearch) {
				q.Warnings = append(q.Warnings, models.PriceWarningCachedSearch)
			}
		}
	}
	return hit.Page
}

func stampGoogleList(page *parseResult) {
	observed := time.Now().UTC()
	page.Hotels = tagHotelSource(page.Hotels, "google_hotels")
	for i := range page.Hotels {
		for j := range page.Hotels[i].Sources {
			q := &page.Hotels[i].Sources[j]
			if q.RetrievedAt.IsZero() {
				q.RetrievedAt = observed
			}
		}
	}
}

func saveGoogleList(client *batchexec.Client, key string, page parseResult) {
	observed := time.Now().UTC()
	for _, h := range page.Hotels {
		for _, q := range h.Sources {
			if q.RetrievedAt.Before(observed) {
				observed = q.RetrievedAt
			}
		}
	}
	// Cap an individual entry as well as the client's global item count.
	refused := page.supplementErr != nil && models.ClassifyProviderError(page.supplementErr) == models.StatusRateLimited
	data, err := json.Marshal(cachedGooglePage{Observed: observed, RPC: page.rpc, Page: page, SupplementRefused: refused})
	if err == nil && len(data) <= 128<<10 {
		client.StoreHotelPage(key, data)
	}
}
