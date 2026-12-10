package travelmcp

import (
	"log/slog"
	"time"

	"github.com/MikkoParkkola/trvl/internal/logredact"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/providers"
)

// Record only attempted searches. Unsupported or unconfigured sources were
// never contacted and must not be counted as upstream failures.
func recordSourceHealth(source, operation string, started time.Time, result *models.ProviderStatus) {
	entry, ok := sourceHealthEntry(source, operation, time.Since(started), result)
	if ok {
		if err := providers.LogHealthSync(entry); err != nil {
			slog.Warn("source health: journal write failed", "error", logredact.Err(err))
		}
	}
}

func sourceHealthEntry(source, operation string, elapsed time.Duration, result *models.ProviderStatus) (providers.HealthEntry, bool) {
	status := result.Status
	switch status {
	case "", models.StatusSkipped, models.StatusDisabled, models.StatusNotConfigured:
		return providers.HealthEntry{}, false
	case models.StatusOK:
		status = "ok"
	case models.StatusTimeout:
		status = "timeout"
	default:
		status = "error"
	}
	entry := providers.HealthEntry{
		Provider: source, Operation: operation, Status: status,
		LatencyMs: elapsed.Milliseconds(), Results: result.Results,
		Error: result.Error,
	}
	if status != "ok" {
		entry.ErrorClass = result.Status
	}
	return entry, true
}
