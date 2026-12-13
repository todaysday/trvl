package travelmcp

import (
	"context"
	"time"

	"github.com/MikkoParkkola/trvl/internal/batchexec"
	"github.com/MikkoParkkola/trvl/internal/models"
)

type googleHealthKey struct{}

// WithGoogleHealth lets the MCP server record native provider searches.
// Standalone library consumers need not write anything to the journal.
func WithGoogleHealth(ctx context.Context) context.Context {
	return context.WithValue(ctx, googleHealthKey{}, true)
}

// ObserveGoogleSearch counts one native search, including its retries and
// any complementary list pages. A round trip can also search both legs.
func ObserveGoogleSearch(ctx context.Context, source, operation string) (context.Context, func(models.ProviderStatus)) {
	if ctx.Value(googleHealthKey{}) != true {
		return ctx, func(models.ProviderStatus) {}
	}
	started := time.Now()
	ctx, sent := batchexec.TrackDispatch(ctx)
	return ctx, func(st models.ProviderStatus) {
		if !sent() || ctx.Err() == context.Canceled {
			return
		}
		// Keep the timeout cause across partial-result normalization and
		// redaction. Other partials include ordinary page limits.
		if st.Status == models.StatusTimeout || st.Status == models.StatusPartial && st.EffectiveReason() == models.ReasonTimeout {
			st.Reason = models.ReasonTimeout
		}
		switch st.Status {
		case models.StatusCheckedHit, models.StatusCheckedNoHit:
			st.Status = models.StatusOK
		case models.StatusRateLimited, models.StatusFailed, models.StatusTimeout, models.StatusError:
			if st.Results > 0 {
				st.Status = models.StatusPartial
			}
		}
		// Keep the error class without journaling destinations or upstream bodies.
		st.Error = ""
		if st.Status != models.StatusOK && st.Status != models.StatusPartial {
			st.Error = source + " search: " + st.Status
		}
		recordSourceHealth(source, operation, started, &st)
	}
}
