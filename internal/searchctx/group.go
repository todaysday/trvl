package searchctx

import (
	"context"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

// Group coalesces searches. A short-lived caller can leave without cancelling
// another caller's work, but the final waiter releases the provider immediately.
type Group struct {
	group  singleflight.Group
	mu     sync.Mutex
	active map[string]*search
}

type search struct {
	ctx     context.Context
	cancel  context.CancelFunc
	waiters int
}

// Do is the regular, synchronous form for callers without request lifetimes.
func (g *Group) Do(key string, fn func() (any, error)) (any, error, bool) {
	return g.do(context.Background(), key, 0, nil, func(context.Context) (any, error) { return fn() })
}

// DoContext preserves values from the first caller and gives the operation
// its own deadline. joined, when non-nil, runs after registering the caller.
func (g *Group) DoContext(ctx context.Context, key string, max time.Duration, joined func(), fn func(context.Context) (any, error)) (any, error) {
	val, err, _ := g.do(ctx, key, max, joined, fn)
	return val, err
}

func (g *Group) do(ctx context.Context, key string, max time.Duration, joined func(), fn func(context.Context) (any, error)) (any, error, bool) {
	if err := ctx.Err(); err != nil {
		return nil, err, false
	}
	g.mu.Lock()
	if g.active == nil {
		g.active = make(map[string]*search)
	}
	run := g.active[key]
	if run == nil {
		run = &search{}
		if max > 0 {
			run.ctx, run.cancel = DetachedWithin(ctx, max)
		} else {
			run.ctx, run.cancel = context.WithCancel(ctx)
		}
		g.active[key] = run
	}
	run.waiters++
	result := g.group.DoChan(key, func() (any, error) {
		defer g.release(key, run, true)
		return fn(run.ctx)
	})
	g.mu.Unlock()
	if joined != nil {
		joined()
	}
	select {
	case <-ctx.Done():
		g.release(key, run, false)
		return nil, ctx.Err(), false
	case r := <-result:
		return r.Val, r.Err, r.Shared
	}
}

func (g *Group) release(key string, run *search, finished bool) {
	g.mu.Lock()
	if !finished {
		run.waiters--
	}
	// An abandoned worker may finish after the next generation has started.
	// Forget only our own run, atomically with last-waiter removal.
	if g.active[key] != run || (!finished && run.waiters > 0) {
		g.mu.Unlock()
		return
	}
	delete(g.active, key)
	g.group.Forget(key)
	g.mu.Unlock()
	run.cancel()
}
