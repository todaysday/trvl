package travelmcp

import (
	"context"
	"errors"
	"testing"
)

// Even if a volume still defines the old Python tool, it must not be launched.
func TestRetiredGHotelsNeverConnects(t *testing.T) {
	fixtureSource(t, "ghotels", map[string]func(map[string]any) any{"search_hotels": func(map[string]any) any { t.Error("retired process invoked"); return nil }})
	if _, err := sourceConfig("ghotels"); !errors.Is(err, ErrUnsupported) {
		t.Fatal(err)
	}
	if got, err := Details(context.Background(), "ghotels", "rooms", nil); err != nil || got.(map[string]any)["capability"] != "unavailable" {
		t.Fatal(err)
	}
}
