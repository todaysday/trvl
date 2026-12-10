package providers

import (
	"fmt"
	"os"
	"path/filepath"
)

// ForkSource identifies a reviewed adapter; connection settings are kept
// separately from the shared registry's enable/disable state.
type ForkSource struct{ ID, Name, Type string }

var forkSources = []ForkSource{
	{"openbnb", "Airbnb", "mcp"}, {"ghotels", "Google Hotels MCP", "mcp"},
	{"pricewin", "PriceWin", "mcp"}, {"virail", "Virail", "mcp"},
	{"go2trip", "Go2Trip", "mcp"}, {"hotelscombined", "HotelsCombined", "adapter"},
	{"12go", "12Go", "adapter"},
}

func ForkSources() []ForkSource { return append([]ForkSource(nil), forkSources...) }

func IsForkSource(id string) bool {
	for _, source := range forkSources {
		if source.ID == id {
			return true
		}
	}
	return false
}

// ForkEnabled reads the same atomic state document used by native providers.
// A configured fork source is enabled by default until explicitly switched off.
func ForkEnabled(id string) (bool, error) {
	if !IsForkSource(id) {
		return false, fmt.Errorf("unknown fork source %q", id)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return false, err
	}
	r := &Registry{statePath: filepath.Join(home, ".trvl", "provider-state.json")}
	_, state, err := r.readRawState()
	if err != nil {
		return false, err
	}
	entry, present := state[id]
	return !present || entry.Enabled, nil
}

// SetForkEnabled uses the native registry's process-safe state writer.
func (r *Registry) SetForkEnabled(id string, enabled bool) error {
	if !IsForkSource(id) {
		return fmt.Errorf("unknown fork source %q", id)
	}
	return r.mutateState(id, true, func(record *sourceProviderState) error {
		record.Enabled = enabled
		return nil
	})
}
