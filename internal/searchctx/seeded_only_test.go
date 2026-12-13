package searchctx

import (
	"context"
	"sync/atomic"
	"testing"
)

func TestSeededSavingsPassDoesNotLaunchOtherSearches(t *testing.T) {
	ctx := StartSeededSavingsPass(t.Context())
	Seed(ctx, "flight:outbound", 42)
	Seed(ctx, "flight:inbound", 64)
	var calls atomic.Int32
	run := func(context.Context) (int, error) {
		calls.Add(1)
		return 99, nil
	}
	for key, want := range map[string]int{"flight:outbound": 42, "flight:inbound": 64, "flight:other-date": 0, "ground:other-route": 0} {
		got, err := Memo(ctx, key, run)
		if got != want || (err != nil) != (want == 0) || calls.Load() != 0 {
			t.Fatalf("%s returned %d and %v with %d queries", key, got, err, calls.Load())
		}
	}
	got, err := Memo(StartSavingsPass(t.Context()), "flight:other-date", run)
	if got != 99 || err != nil || calls.Load() != 1 {
		t.Fatalf("explicit savings pass lost its normal scope: %d %v calls=%d", got, err, calls.Load())
	}
}
