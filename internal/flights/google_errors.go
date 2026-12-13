package flights

import (
	"errors"
	"fmt"
	"slices"
	"strings"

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
	declined := errors.Is(err, batchexec.ErrDeclined) || st.EffectiveReason() == models.ReasonBlocked
	if !declined && !errors.Is(err, models.ErrRateLimited) && !errors.Is(err, batchexec.ErrRefused) && st.EffectiveReason() != models.ReasonUnavailable {
		return st
	}
	st.RetryAt, st.RetryAfterSeconds, st.CooldownScope = client.GoogleRetryInfo("google_flights")
	switch {
	case st.RetryAt != "":
		st.FixHintCode = googleCooldownCode
		st.FixHint = "Retry Google Flights after " + st.RetryAt
		st.Reason = st.EffectiveReason()
		if errors.Is(err, errGoogleRPC13) && st.CooldownScope == "google_flights" {
			st.Error = "Google Flights returned RPC code 13. The local Flights cooldown lasts until " + st.RetryAt + "."
			st.Reason = models.ReasonRateLimited
		}
	case declined:
		st.FixHintCode = googleDeclinedCode
		st.FixHint = "Google Flights declined the request without a retry time. Check the itinerary or select another source."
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

// Live calendar and grid callers receive an error. CalendarSourceResult
// also needs the original status, including the clock from the same client.
type googleCalendarError struct {
	cause  error
	status models.ProviderStatus
}

func (e *googleCalendarError) Unwrap() error { return e.cause }

func (e *googleCalendarError) Error() string {
	if e.status.RetryAt != "" && !errors.Is(e.cause, batchexec.ErrRefused) {
		return e.cause.Error() + ". " + e.status.FixHint
	}
	return e.cause.Error()
}

func googleFlightRetryError(client *batchexec.Client, err error) error {
	st := googleFlightFailure(client, "google_flights", "google_flights", err)
	if st.FixHintCode == "" {
		return err
	}
	return &googleCalendarError{cause: err, status: st}
}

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
	switch code {
	case 13:
		return errGoogleRPC13
	case 8:
		return fmt.Errorf("google flights quota refusal (RPC code 8, RESOURCE_EXHAUSTED): %w", models.ErrRateLimited)
	default:
		return fmt.Errorf("google flights (code %d): %w", code, batchexec.ErrDeclined)
	}
}
