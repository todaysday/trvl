package hotels

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/MikkoParkkola/trvl/internal/batchexec"
	"github.com/MikkoParkkola/trvl/internal/models"
)

// One recorded Google outcome per lookup (#813, #826 design rev 6).
//
// A googleCall is the ordered events of one Google call or one search run,
// written by the goroutine making the requests and frozen once returned. A
// googleOutcome belongs to one lookup and changes only through merge, which
// takes the call and the caller's settled decision: settled clears, otherwise
// the call's strongest refusal is recorded, and nothing else touches it.

type googleEventKind int

const (
	googleAnswered googleEventKind = iota // a live Google reply, with or without data
	googleRefused                         // refusal class: 429, quota, cooldown skip, block, 503
	googleFailed                          // any other failure: timeout, parse, 404, empty page
)

type googleEvent struct {
	kind googleEventKind
	err  error
}

type googleCall struct {
	events []googleEvent
}

// note records one Google request. status is the raw HTTP status when the
// client returned one (a refusal arrives as a status with a nil error); err
// is the request's error. Classification lives here and nowhere else.
func (c *googleCall) note(status int, err error) {
	if err == nil && status != 0 && status != http.StatusOK {
		err = fmt.Errorf("google returned HTTP %d", status)
	}
	switch {
	case err == nil:
		c.events = append(c.events, googleEvent{kind: googleAnswered})
	case errors.Is(err, batchexec.ErrRefused) || models.ClassifyProviderError(err) == models.StatusRateLimited:
		c.events = append(c.events, googleEvent{kind: googleRefused, err: rateLimitWrap(err)})
	default:
		c.events = append(c.events, googleEvent{kind: googleFailed, err: err})
	}
}

// answered reports whether Google replied live to any request in the call.
func (c googleCall) answered() bool {
	for _, e := range c.events {
		if e.kind == googleAnswered {
			return true
		}
	}
	return false
}

// clone returns a copy whose events the caller may change freely.
func (c googleCall) clone() googleCall {
	return googleCall{events: slices.Clone(c.events)}
}

// primaryErr returns the first request's error when it was not answered: the
// search's primary Google fetch, which a provider status reports.
func (c googleCall) primaryErr() error {
	if len(c.events) == 0 || c.events[0].kind == googleAnswered {
		return nil
	}
	return c.events[0].err
}

// refusal returns the call's strongest refusal, or nil.
func (c googleCall) refusal() error {
	var r error
	for _, e := range c.events {
		if e.kind == googleRefused {
			r = strongerRefusal(r, e.err)
		}
	}
	return r
}

type googleOutcome struct {
	strongest error
	settled   bool
}

// merge folds one call into the lookup's outcome. settled is the caller's
// decision that it holds the target's Google data (or, for a by-name lookup,
// that Google answered for this exact hotel); it alone clears a refusal, and it
// is final: once the lookup holds its answer, a later refusal cannot have
// hidden anything it needs.
func (o *googleOutcome) merge(c googleCall, settled bool) {
	if settled || o.settled {
		o.strongest, o.settled = nil, true
		return
	}
	if r := c.refusal(); r != nil {
		o.strongest = strongerRefusal(o.strongest, r)
	}
}

// Err returns the recorded refusal, wrapping models.ErrRateLimited, or nil.
func (o *googleOutcome) Err() error { return o.strongest }

// strongerRefusal applies the precedence rule: a cooldown-armed refusal
// (carrying the retry clock) beats a plain one and is never replaced by one;
// between equals the newer wins.
func strongerRefusal(cur, next error) error {
	if cur != nil && googleCooldown(cur) && !googleCooldown(next) {
		return cur
	}
	return next
}

// rateLimitWrap makes a refusal satisfy errors.Is(models.ErrRateLimited)
// while keeping the original error (ErrBlocked, a bare 503) in the chain.
func rateLimitWrap(err error) error {
	if errors.Is(err, models.ErrRateLimited) {
		return err
	}
	return fmt.Errorf("%w: %w", models.ErrRateLimited, err)
}

// Read the hotel deadline directly. A second HTTP call to discover the
// deadline could race its expiry and would not be a hotel search result.
func googleCooldownErr(ctx context.Context, client *batchexec.Client, op string, status int) error {
	if status != http.StatusTooManyRequests && status != http.StatusOK {
		return fmt.Errorf("%s refused (HTTP %d): %w", op, status, models.ErrRateLimited)
	}
	err := fmt.Errorf("%s refused (HTTP %d): %w: %w", op, status, models.ErrRateLimited, batchexec.ErrRefused)
	if ctx.Err() != nil {
		return fmt.Errorf("%w: %w", err, ctx.Err())
	}
	if until := client.GoogleHotelsCooldownUntil(); !until.IsZero() {
		retry := until.UTC().Add(time.Second - 1).Truncate(time.Second)
		return fmt.Errorf("%w; retry after %s", err, retry.Format(time.RFC3339))
	}
	return err
}

// googleCooldown reports whether a refusal armed Google's cooldown. Its only
// callers pass original error values (the recorded refusal, strongerRefusal's
// inputs), never a flattened status string, so the sentinel is enough.
func googleCooldown(err error) bool {
	return errors.Is(err, batchexec.ErrRefused)
}

// Explain the first refusal, a later missing page, and a locally skipped call
// using the same transport deadline. Keep the actual outage/block reason.
func annotateGoogleRetry(st *models.ProviderStatus, client *batchexec.Client, err error) {
	if err == nil {
		return
	}
	declined := errors.Is(err, batchexec.ErrDeclined) || errors.Is(err, batchexec.ErrBlocked)
	if !declined && !errors.Is(err, batchexec.ErrRefused) && models.ClassifyProviderError(err) != models.StatusRateLimited && st.EffectiveReason() != models.ReasonUnavailable {
		return
	}
	st.RetryAt, st.RetryAfterSeconds, st.CooldownScope = client.GoogleRetryInfo("google_hotels")
	switch {
	case st.RetryAt != "":
		st.Reason = st.EffectiveReason()
		st.FixHintCode = "GOOGLE_COOLDOWN"
		st.FixHint = "Retry Google Hotels after " + st.RetryAt
	case declined:
		st.FixHintCode = "GOOGLE_DECLINED"
		st.FixHint = "Google Hotels declined the request without a retry time. Check the stay or select another source."
	}
}
