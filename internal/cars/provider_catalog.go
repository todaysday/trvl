package cars

import (
	"os"
	"strings"

	"github.com/MikkoParkkola/trvl/internal/sources"
)

var marketedProviderNames = sources.Valid(sources.Cars)

// HasSkyscannerKey reports local configuration without contacting the provider.
func HasSkyscannerKey() bool {
	return strings.TrimSpace(os.Getenv(skyscannerAPIKeyEnv)) != ""
}

// MarketedProviderNames returns the user-facing rental-car provider catalog.
func MarketedProviderNames() []string {
	return append([]string(nil), marketedProviderNames...)
}

// MarketedProviderCount returns the user-facing rental-car provider count.
func MarketedProviderCount() int {
	return len(marketedProviderNames)
}
