package searchctx

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestSearchGroupOnlyLastWaiterCancelsProvider(t *testing.T) {
	var g Group
	ctx1, cancel1 := context.WithCancel(t.Context())
	ctx2, cancel2 := context.WithCancel(t.Context())
	defer cancel1()
	defer cancel2()
	started := make(chan context.Context, 1)
	stopped := make(chan struct{})
	first, second := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := g.DoContext(ctx1, "same", 5*time.Second, nil, func(ctx context.Context) (any, error) {
			started <- ctx
			<-ctx.Done()
			close(stopped)
			return nil, ctx.Err()
		})
		first <- err
	}()
	var worker context.Context
	select {
	case worker = <-started:
	case <-time.After(time.Second):
		t.Fatal("worker not started")
	}
	joined := make(chan struct{})
	go func() {
		_, err := g.DoContext(ctx2, "same", 5*time.Second, func() { close(joined) }, func(context.Context) (any, error) {
			return nil, errors.New("duplicate search")
		})
		second <- err
	}()
	<-joined
	cancel1()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Fatalf("first returned %v", err)
	}
	if err := worker.Err(); err != nil {
		t.Fatalf("other caller lost work: %v", err)
	}
	cancel2()
	if err := <-second; !errors.Is(err, context.Canceled) {
		t.Fatalf("second returned %v", err)
	}
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("last caller left but provider remained active")
	}
	v, err := g.DoContext(t.Context(), "same", time.Second, nil, func(context.Context) (any, error) { return "fresh", nil })
	if err != nil || v != "fresh" {
		t.Fatalf("new request got stale work: %v, %v", v, err)
	}
}

func TestSearchGroupCancelledArrivalAndIndependentKeys(t *testing.T) {
	var g Group
	dead, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := g.DoContext(dead, "a", time.Second, nil, func(context.Context) (any, error) { return nil, errors.New("unexpected start") })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("already cancelled call returned %v", err)
	}
	v, err := g.DoContext(t.Context(), "a", time.Second, nil, func(ctx context.Context) (any, error) {
		return g.DoContext(ctx, "b", time.Second, nil, func(context.Context) (any, error) { return "other", nil })
	})
	if err != nil || v != "other" {
		t.Fatalf("distinct keys interfered: %v, %v", v, err)
	}
}
