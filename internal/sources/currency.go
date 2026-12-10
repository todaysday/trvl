package sources

import "context"

// RequestUSD is the fixed quote currency for MCP searches. An adapter may
// be market-bound. A request is never evidence of the response currency.
const RequestUSD = "USD"

type currencyKey struct{}

// WithUSDQuotes carries the MCP request policy through composed searches
// whose intermediate APIs have no currency argument.
func WithUSDQuotes(ctx context.Context) context.Context {
	return context.WithValue(ctx, currencyKey{}, RequestUSD)
}

// RequestCurrency is empty for callers outside the MCP quote path.
func RequestCurrency(ctx context.Context) string {
	currency, _ := ctx.Value(currencyKey{}).(string)
	return currency
}
