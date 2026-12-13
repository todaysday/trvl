package hotels

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

type hotelCacheKey struct{}

type hotelSearchCache struct {
	rooms, agoda, google sync.Map
	refusalMu            sync.Mutex
	googleListErr        error
}

// A refusal during discovery also applies to the downstream details of
// this operation. Other providers still run and a new request starts fresh.
func rememberGoogleListRefusal(ctx context.Context, err error) {
	if cache := hotelCache(ctx); cache != nil && err != nil {
		cache.refusalMu.Lock()
		cache.googleListErr = strongerRefusal(cache.googleListErr, err)
		cache.refusalMu.Unlock()
	}
}

func googleListRefusal(ctx context.Context) error {
	if cache := hotelCache(ctx); cache != nil {
		cache.refusalMu.Lock()
		defer cache.refusalMu.Unlock()
		return cache.googleListErr
	}
	return nil
}

// WithHotelSearchCache shares matching lookups only within this operation.
// A new request, including explicit re-verification, starts with no results.
func WithHotelSearchCache(ctx context.Context) context.Context {
	if hotelCache(ctx) != nil {
		return ctx
	}
	return context.WithValue(ctx, hotelCacheKey{}, &hotelSearchCache{})
}

func hotelCache(ctx context.Context) *hotelSearchCache {
	c, _ := ctx.Value(hotelCacheKey{}).(*hotelSearchCache)
	return c
}

type hotelLookup[T any] struct {
	done   chan struct{}
	result T
	err    error
}

// Each map holds one result type. Waiters can leave independently. Never
// retain a timeout or cancellation for a later stage with its own budget.
func cachedHotelLookup[T any](ctx context.Context, entries *sync.Map, key string, fetch func() (T, error)) (T, error) {
	var zero T
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	next := &hotelLookup[T]{done: make(chan struct{})}
	v, loaded := entries.LoadOrStore(key, next)
	if loaded {
		entry := v.(*hotelLookup[T])
		select {
		case <-ctx.Done():
			return zero, ctx.Err()
		case <-entry.done:
			return entry.result, entry.err
		}
	}
	defer close(next.done)
	next.result, next.err = fetch()
	if errors.Is(next.err, context.Canceled) || errors.Is(next.err, context.DeadlineExceeded) {
		entries.Delete(key)
	}
	return next.result, next.err
}

func roomLookupKey(ctx context.Context, opts RoomSearchOptions) string {
	opts.Location = englishHotelCity(opts.Location)
	opts.Currency = strings.ToUpper(opts.Currency)
	opts.ChildrenAges = append([]int(nil), opts.ChildrenAges...)
	selected := sources.From(ctx)
	slices.Sort(selected)
	data, _ := json.Marshal(struct {
		Options RoomSearchOptions
		Sources []string
	}{opts, selected})
	return string(data)
}

func cloneRoomAvailability(av *RoomAvailability) *RoomAvailability {
	if av == nil {
		return nil
	}
	cloneBool := func(p *bool) *bool {
		if p == nil {
			return nil
		}
		value := *p
		return &value
	}
	out := *av
	out.Rooms = slices.Clone(av.Rooms)
	for i := range out.Rooms {
		r := &out.Rooms[i]
		r.SourceRefs = slices.Clone(r.SourceRefs)
		r.Amenities = slices.Clone(r.Amenities)
		r.Refundable = cloneBool(r.Refundable)
		r.FreeCancellation = cloneBool(r.FreeCancellation)
		r.BreakfastIncluded = cloneBool(r.BreakfastIncluded)
		r.TaxesFeesIncluded = cloneBool(r.TaxesFeesIncluded)
		r.InventoryOptions = (models.Room{InventoryOptions: r.InventoryOptions}).Clone().InventoryOptions
	}
	return &out
}

// Both price and room fallbacks ask for the same Google page. Reuse it only
// for identical filters and never let this lookup start a city-wide fanout.
func googleFallbackSearch(ctx context.Context, location string, opts HotelSearchOptions) (*models.HotelSearchResult, googleCall, error) {
	if !sources.Selected(ctx, "google_hotels") {
		return &models.HotelSearchResult{}, googleCall{}, nil
	}
	opts.Sources = []string{"google_hotels"}
	opts.googleLookup = true
	run := func() (hotelSearchRun, error) {
		res, call, err := searchHotelsCall(ctx, DefaultClient(), location, opts)
		return hotelSearchRun{result: res, call: call}, err
	}
	cache := hotelCache(ctx)
	if cache == nil {
		return searchHotelsCall(ctx, DefaultClient(), location, opts)
	}
	result, err := cachedHotelLookup(ctx, &cache.google, hotelSearchKey(location, opts), run)
	out, err := sharedHotelRun(result, err)
	return out.result, out.call, err
}
