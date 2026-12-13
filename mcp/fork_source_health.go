package mcp

import (
	"os"
	"path/filepath"

	"github.com/MikkoParkkola/trvl/internal/providers"
)

func latestForkSourceHealth() (map[string]providers.ProviderHealth, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	return providers.ReadHealthSummary(filepath.Join(home, ".trvl"))
}
