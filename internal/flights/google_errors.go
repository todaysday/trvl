package flights

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/batchexec"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/travelmcp"
)

const (
	googleCooldownCode = "GOOGLE_COOLDOWN"
	googleDeclinedCode = "GOOGLE_DECLINED"
)

var errGoogleRPC13 = fmt.Errorf("Google Flights returned RPC code 13. Applying a cooldown: %w", models.ErrRateLimited)

// The transport already honors Retry-After and coordinates all Google calls.
// Surface the actual gate even on the first refusal, without issuing a probe.
func googleFlightFailure(client *batchexec.Client, id, name string, err error) models.ProviderStatus {
	st := models.ProviderStatus{ID: id, Name: name, Status: models.ClassifyProviderError(err), Error: err.Error()}
	if errors.Is(err, batchexec.ErrDeclined) {
		st.FixHintCode = googleDeclinedCode
		st.FixHint = "Google Flights declined the request without a retry time. Check the itinerary or select another source."
		return st
	}
	if !errors.Is(err, models.ErrRateLimited) || st.EffectiveReason() != models.ReasonRateLimited {
		return st
	}
	st.FixHintCode = googleCooldownCode
	st.FixHint = "Retry Google Flights after its cooldown ends"
	if until := client.GoogleFlightsCooldownUntil(); !until.IsZero() {
		// Round up so a client following the hint cannot arrive too early.
		retry := until.UTC().Add(time.Second - 1).Truncate(time.Second)
		st.FixHint = "Retry Google Flights after " + retry.Format(time.RFC3339)
		if errors.Is(err, errGoogleRPC13) && client.GoogleCooldownUntil().IsZero() {
			// A bare RPC status does not specify the reason or a retry
			// interval. Keep the typed backoff while identifying its scope.
			st.Error = "Google Flights returned RPC code 13. The local Flights cooldown lasts until " + retry.Format(time.RFC3339) + "."
			st.Reason = models.ReasonRateLimited
		}
	}
	return st
}

func googleRefusedSearch(statuses []models.ProviderStatus) bool {
	return slices.ContainsFunc(statuses, func(st models.ProviderStatus) bool {
		return st.FixHintCode == googleCooldownCode || st.FixHintCode == googleDeclinedCode
	})
}

// An outage may justify a separate search too. Do not mistake a failed
// unrelated provider or a successful zero-result search for a Google outage.
func googleUnavailable(statuses []models.ProviderStatus) bool {
	return googleRefusedSearch(statuses) || slices.ContainsFunc(statuses, func(st models.ProviderStatus) bool {
		if st.ID != "google_flights" && !strings.HasSuffix(st.ID, ":google_flights") {
			return false
		}
		switch st.Status {
		case models.StatusTimeout, models.StatusRateLimited, models.StatusCircuitBroken:
			return true
		case models.StatusFailed, models.StatusError:
			switch st.EffectiveReason() {
			case models.ReasonTimeout, models.ReasonDNS, models.ReasonNetwork, models.ReasonUnavailable, models.ReasonBlocked, models.ReasonRateLimited:
				return true
			}
		}
		return false
	})
}

// GoogleSearchAlternatives is only a suggestion for a separate search. Never
// widen the current request, repeat an already selected provider, or invite
// callers to drop a fare constraint to get a result.
func GoogleSearchAlternatives(statuses []models.ProviderStatus, opts SearchOptions) []string {
	if len(opts.Sources) != 1 || opts.Sources[0] != "google_flights" || !googleUnavailable(statuses) {
		return nil
	}
	// Native Kiwi supports returns. PriceWin is composed from two one-ways.
	opts.ReturnDate = ""
	if !kiwiEligibleOptions(opts) {
		return nil
	}
	choices := []string{"kiwi"}
	if travelmcp.Enabled("pricewin") {
		choices = append(choices, "pricewin")
	}
	if travelmcp.Enabled("go2trip") {
		choices = append(choices, "go2trip")
	}
	return choices
}

// Google Flights error wording lives here so every path names a refusal the
// same way, and the provider reason reads rate_limited for a quota refusal or
// cooldown rather than other or blocked (MIK-8036).

// googleRequestError describes a Google Flights request that was not answered:
// skipped during a cooldown, or failed in transport. A cooldown skip keeps the
// batchexec error in the chain, so its retry time reaches the user.
func googleRequestError(err error) error {
	if errors.Is(err, batchexec.ErrRefused) {
		return fmt.Errorf("google flights cooling down: %w: %w", models.ErrRateLimited, err)
	}
	return fmt.Errorf("request failed: %w", err)
}

// googleNonFlightError describes an HTTP 200 whose payload is not flights: a
// wrb.fr status row, a rate-limit error object, or a challenge page.
func googleNonFlightError(body []byte) error {
	if code, ok := batchexec.WrbStatus(body); ok && code > 0 {
		// A search rejected with status 9 has no quota signal or deadline.
		// Preserve the distinct upstream refusal instead of advising retries.
		if code == 9 {
			return fmt.Errorf("google flights (code %d): %w", code, batchexec.ErrDeclined)
		}
		return googleWrbError(code)
	}
	if batchexec.QuotaRefusal(200, body) {
		return fmt.Errorf("google flights quota refusal (rate-limit error object): %w", models.ErrRateLimited)
	}
	return fmt.Errorf("google flights returned a non-flight error/challenge payload: %w", models.ErrRateLimited)
}

// googleWrbError describes a Google Flights rejection carried as a wrb.fr
// status. Bare code 13 triggers a local backoff but does not establish that
// Google signaled a quota violation. Preserve the typed retryable error.
func googleWrbError(code int) error {
	if code == 13 {
		return errGoogleRPC13
	}
	return fmt.Errorf("google flights declined the request (code %d): %w", code, models.ErrRateLimited)
}
