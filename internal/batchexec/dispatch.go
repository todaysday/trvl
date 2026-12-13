package batchexec

import (
	"context"
	"sync/atomic"
)

type dispatchKey struct{}

// TrackDispatch marks one operation when at least one network request
// reaches the HTTP client. Cached replies and local refusals leave it false.
func TrackDispatch(ctx context.Context) (context.Context, func() bool) {
	var sent atomic.Bool
	return context.WithValue(ctx, dispatchKey{}, &sent), sent.Load
}

func markDispatch(ctx context.Context) {
	if sent, ok := ctx.Value(dispatchKey{}).(*atomic.Bool); ok {
		sent.Store(true)
	}
}
