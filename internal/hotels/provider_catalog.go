package hotels

// marketedKeylessProviderNames lists the hotel sources a default search runs
// with no API key or setup. Expedia needs an endpoint; Airbnb is a catalog
// provider that runs only once configured.
var marketedKeylessProviderNames = []string{
	"google_hotels",
	"trivago",
	"hostelworld",
	"hometogo",
	"anyplace",
	"uniplaces",
	"wunderflats",
	"housinganywhere",
	"landing",
	"spotahome",
	"flatio",
	"blueground",
	"agoda",
	"booking",
}

// MarketedKeylessProviderNames returns the keyless hotel source catalog used
// by public claims. The slice is a copy so callers cannot mutate it.
func MarketedKeylessProviderNames() []string {
	return append([]string(nil), marketedKeylessProviderNames...)
}
