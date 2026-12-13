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
	case models.StatusOK, models.StatusPartial, models.StatusTimeout:
		// Keep partial inventory distinct from a failed search. A requested
		// result target or page cap may still leave more pages upstream.
	default:
		status = "error"
	}
	entry := providers.HealthEntry{
		Provider: source, Operation: operation, Status: status,
		LatencyMs: elapsed.Milliseconds(), Results: result.Results,
		Error: result.Error,
	}
	if status == models.StatusPartial && result.EffectiveReason() == models.ReasonTimeout {
		entry.ErrorClass = models.StatusTimeout
	} else if status != models.StatusOK && status != models.StatusPartial {
		entry.ErrorClass = result.Status
	}
	return entry, true
}
