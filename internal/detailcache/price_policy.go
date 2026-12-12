package detailcache

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// PricePolicy governs the age of a provider observation independently of
// the idle timeout of the file containing it. Reading a file never makes a
// quote newer. A detail ID always remains usable for its original references.
type PricePolicy struct {
	ForceRefresh bool
	MaxAge       time.Duration
	StaleIfError bool
}

type pricePolicyKey struct{}

func PricePolicyFrom(ctx context.Context) PricePolicy {
	if p, ok := ctx.Value(pricePolicyKey{}).(PricePolicy); ok {
		return p
	}
	return PricePolicy{MaxAge: TTL}
}

// WithPricePolicy validates top-level MCP controls once, without persisting
// them in reusable trip parameters or leaking them to other providers.
func WithPricePolicy(ctx context.Context, args map[string]any) (context.Context, error) {
	p := PricePolicyFrom(ctx)
	for key, flag := range map[string]*bool{"force_refresh": &p.ForceRefresh, "stale_if_error": &p.StaleIfError} {
		if value, exists := args[key]; exists {
			v, ok := value.(bool)
			if !ok {
				return nil, fmt.Errorf("%s must be a boolean", key)
			}
			*flag = v
		}
	}
	if value, exists := args["max_price_age"]; exists {
		b, err := json.Marshal(value)
		var seconds int64
		if value == nil || err != nil || json.Unmarshal(b, &seconds) != nil || seconds < 0 || seconds > (1<<63-1)/int64(time.Second) {
			return nil, fmt.Errorf("max_price_age must be a nonnegative whole number of seconds")
		}
		p.MaxAge = time.Duration(seconds) * time.Second
	}
	return context.WithValue(ctx, pricePolicyKey{}, p), nil
}

func (p PricePolicy) Fresh(observed, now time.Time) bool {
	return !p.ForceRefresh && !observed.IsZero() && !observed.After(now) && now.Sub(observed) < p.MaxAge
}
