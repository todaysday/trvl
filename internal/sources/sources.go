// Package sources carries the caller's provider selection through composed
// searches. It has no provider dependencies: scopes remain immutable context
// values, and cache keys use the same canonical spelling as dispatch.
package sources

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
)

type Category string

const (
	Hotels  Category = "hotels"
	Flights Category = "flights"
	Ground  Category = "ground"
	Cars    Category = "cars"
	none             = "__no_selected_sources__"
)

var catalog = map[Category][]string{
	Cars:    {"skyscanner"},
	Hotels:  {"google_hotels", "trivago", "hometogo", "anyplace", "uniplaces", "wunderflats", "housinganywhere", "landing", "spotahome", "flatio", "blueground", "agoda", "booking", "expedia", "airbnb", "hostelworld", "vrbo", "openstreetmap-hotels", "external", "openbnb", "pricewin", "hotelscombined"},
	Flights: {"google_flights", "kiwi", "skiplagged", "ryanair", "wizzair", "transavia", "easyjet", "vueling", "norwegian", "afklm", "pricewin", "virail", "go2trip"},
	Ground:  {"distribusion", "rome2rio", "flixbus", "regiojet", "eurostar", "eurostar snap", "ns", "db", "trainline", "oebb", "swiss_transport", "vr", "renfe", "trenitalia", "italo", "tallink", "stenaline", "dfds", "vikingline", "eckeroline", "finnlines", "ferryhopper", "european_sleeper", "snalltaget", "transitous", "sncf", "virail", "12go"},
}

type contextKey struct{}

// Valid returns the stable, sorted provider IDs accepted for one category.
// An empty category returns the union for composed requests.
func Valid(category Category) []string {
	seen := map[string]bool{}
	for c, names := range catalog {
		if category != "" && c != category {
			continue
		}
		for _, name := range names {
			seen[name] = true
		}
	}
	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func canonical(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	name = strings.TrimPrefix(name, "trvl.")
	switch name {
	case "google":
		return "google_hotels"
	case "googleflights":
		return "google_flights"
	case "wizz", "wizz_air":
		return "wizzair"
	case "af-klm", "airfranceklm":
		return "afklm"
	case "booking.com":
		return "booking"
	case "digitransit":
		return "vr"
	default:
		return name
	}
}

const retiredGoogleID = "ghotels"

// Retired identifies a removed adapter even in a persisted card or config.
// External providers can have IDs outside the built-in catalog.
func Retired(name string) bool { return canonical(name) == retiredGoogleID }

// Normalize validates before any provider I/O. "all" may appear only alone;
// mixing it with a restriction would otherwise silently widen the search.
func Normalize(names []string, category Category) ([]string, error) {
	valid := Valid(category)
	seen := map[string]bool{}
	for _, name := range names {
		if category == Flights && strings.TrimPrefix(strings.ToLower(strings.TrimSpace(name)), "trvl.") == "google" {
			name = "google_flights"
		} else {
			name = canonical(name)
		}
		if name == "" {
			return nil, fmt.Errorf("sources must contain non-empty IDs; valid sources: %s", strings.Join(valid, ", "))
		}
		if name != "all" && !slices.Contains(valid, name) {
			kind := "source"
			if category != "" {
				kind = string(category) + " source"
			}
			return nil, fmt.Errorf("unknown %s %q, valid sources include %s", kind, name, strings.Join(valid, ", "))
		}
		seen[name] = true
	}
	if seen["all"] {
		if len(seen) != 1 {
			return nil, fmt.Errorf("sources: all cannot be combined with individual IDs")
		}
		return nil, nil
	}
	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	sort.Strings(out)
	return out, nil
}

// With stores a validated global selection, including an explicit all reset.
func With(ctx context.Context, names []string) (context.Context, error) {
	normalized, err := Normalize(names, "")
	if err != nil {
		return ctx, err
	}
	return context.WithValue(ctx, contextKey{}, normalized), nil
}

func From(ctx context.Context) []string {
	names, _ := ctx.Value(contextKey{}).([]string)
	return append([]string(nil), names...)
}

// Bind applies explicit domain options or inherits a composed request's scope.
// If a composed request selected only sources from another category, this
// category runs none. It must never quietly fall back to all native providers.
func Bind(ctx context.Context, explicit []string, category Category) (context.Context, []string, error) {
	if explicit != nil {
		if len(explicit) == 1 && explicit[0] == none {
			return ctx, explicit, nil
		}
		names, err := Normalize(explicit, category)
		if err != nil {
			return ctx, nil, err
		}
		if len(names) == 0 && len(From(ctx)) > 0 {
			return Bind(ctx, nil, category)
		}
		for _, name := range names {
			if !Selected(ctx, name) {
				return ctx, nil, fmt.Errorf("source %s is outside the inherited sources", name)
			}
		}
		ctx = context.WithValue(ctx, contextKey{}, names)
		return ctx, names, nil
	}
	names := From(ctx)
	if len(names) == 0 {
		return ctx, nil, nil
	}
	valid := Valid(category)
	filtered := make([]string, 0, len(names))
	for _, name := range names {
		if slices.Contains(valid, name) {
			filtered = append(filtered, name)
		}
	}
	if len(filtered) == 0 {
		filtered = []string{none}
	}
	return ctx, filtered, nil
}

func Allows(names []string, name string) bool {
	name = canonical(name)
	return name != retiredGoogleID && (len(names) == 0 || slices.Contains(names, name))
}

// Selected is useful at detail/fallback boundaries where there are no options.
func Selected(ctx context.Context, name string) bool { return Allows(From(ctx), name) }

func Key(names []string) string { return strings.Join(names, ",") }

func ContextKey(ctx context.Context) string { return Key(From(ctx)) }

// AnyRuntime tells the hotel pipeline whether native configured providers may
// contribute. The runtime applies the individual filter again before dispatch.
func AnyRuntime(names []string) bool {
	for _, name := range []string{"external", "airbnb", "booking", "hostelworld", "vrbo", "openstreetmap-hotels"} {
		if Allows(names, name) {
			return true
		}
	}
	return false
}

// Require stops a provider-specific detail/fallback route before network I/O.
func Require(ctx context.Context, name string) error {
	if !Selected(ctx, name) {
		return fmt.Errorf("source %s is outside the requested sources", name)
	}
	return nil
}

// ConfigurationKey separates cached requests across endpoint/enablement changes
// without placing configuration contents or credentials in a key or log.
func ConfigurationKey() string {
	path := os.Getenv("TRVL_MCP_CONFIG")
	if path == "" {
		return "none"
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "unavailable"
	}
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:16])
}

// CopyTo carries an existing trusted scope onto another internal context. It
// also preserves the empty-category sentinel used by composed searches.
func CopyTo(target, source context.Context) context.Context {
	return context.WithValue(target, contextKey{}, From(source))
}

// Family identifies shared inventory for reporting. Never use it as a
// dispatch key: two clients for one marketplace can return different rates.
func Family(name string) string {
	switch id := canonical(name); id {
	case "openbnb":
		return "airbnb"
	case "google hotels":
		return "google_hotels"
	case "eurostar snap":
		return "eurostar"
	case "booking com":
		return "booking"
	case "agoda.com":
		return "agoda"
	default:
		return id
	}
}
