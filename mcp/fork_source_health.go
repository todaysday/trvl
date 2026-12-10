package mcp

import (
	"os"
	"path/filepath"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/providers"
)

func latestForkSourceHealth() (map[string]providers.HealthEntry, error) {
	result := map[string]providers.HealthEntry{}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	entries, err := providers.ReadHealthLog(filepath.Join(home, ".trvl"), 0)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		result[entry.Provider] = entry
	}
	return result, nil
}

func healthEntryStatus(entry providers.HealthEntry) string {
	if entry.ErrorClass == models.StatusPartial {
		return models.StatusPartial
	}
	return entry.Status
}
