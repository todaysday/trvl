package detailcache

import (
	"context"
	"testing"
	"time"
)

func TestPricePolicyAbsoluteAge(t *testing.T) {
	now := time.Now()
	ctx := context.Background()
	p := PricePolicyFrom(ctx)
	if p.MaxAge != TTL || p.StaleIfError || p.ForceRefresh || p.Fresh(time.Time{}, now) || p.Fresh(now.Add(time.Second), now) || p.Fresh(now.Add(-TTL), now) || !p.Fresh(now.Add(-TTL+time.Second), now) {
		t.Fatalf("default quote policy: %+v", p)
	}
	for _, tc := range []struct {
		args  map[string]any
		fresh bool
	}{
		{map[string]any{"max_price_age": 0}, false},
		{map[string]any{"max_price_age": float64(60)}, true},
		{map[string]any{"max_price_age": 9}, false},
		{map[string]any{"force_refresh": true, "stale_if_error": true}, false},
	} {
		scoped, err := WithPricePolicy(ctx, tc.args)
		if err != nil {
			t.Fatal(err)
		}
		policy := PricePolicyFrom(scoped)
		if policy.Fresh(now.Add(-10*time.Second), now) != tc.fresh || policy.StaleIfError != (tc.args["stale_if_error"] == true) || PricePolicyFrom(ctx) != p {
			t.Fatalf("wrong or leaked policy %+v for %+v", policy, tc.args)
		}
	}
	for _, invalid := range []map[string]any{
		{"max_price_age": 0.5}, {"max_price_age": nil}, {"max_price_age": "600"}, {"max_price_age": -1}, {"max_price_age": int64(1<<63 - 1)},
		{"force_refresh": 1}, {"stale_if_error": "yes"},
	} {
		if _, err := WithPricePolicy(ctx, invalid); err == nil {
			t.Errorf("accepted invalid freshness control %+v", invalid)
		}
	}
}
