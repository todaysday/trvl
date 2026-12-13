package batchexec

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/filelock"
	"github.com/MikkoParkkola/trvl/internal/logredact"
)

const (
	// googleRefusalFloor is the cooldown when Google returns HTTP 429 and
	// names no wait. A present Retry-After or retryAfterSeconds replaces it.
	googleRefusalFloor = 60 * time.Second

	// googleRefusalLong is the cooldown for a wrb.fr status 13 (or a rate-limit
	// error object) that carries no wait hint. Google does not publish this
	// duration; 15 minutes is long enough that a round trip and a date scan
	// stop adding requests, and short enough that a later search can try again.
	googleRefusalLong = 15 * time.Minute

	// googleRefusalCap stops a hostile or broken Retry-After from sticking
	// for days. The same bound applies to retryAfterSeconds.
	googleRefusalCap = 15 * time.Minute

	googleRefusalFilename = "google-refusal"
)

type googleScope uint8

const (
	googleShared googleScope = iota
	googleFlights
	googleHotels
	googleScopeCount
)

func (s googleScope) String() string {
	switch s {
	case googleFlights:
		return "google_flights"
	case googleHotels:
		return "google_hotels"
	default:
		return "google_shared"
	}
}

// Keep all operations of the same product together, including calendars,
// details and HTML pages. Unrecognized routes retain the shared policy.
func googleProduct(path string) googleScope {
	switch {
	case strings.HasPrefix(path, "/_/FlightsFrontendUi/"), path == "/travel/flights", strings.HasPrefix(path, "/travel/flights/"):
		return googleFlights
	case path == "/_/TravelFrontendUi/data/batchexecute", path == "/travel/hotels", strings.HasPrefix(path, "/travel/hotels/"):
		return googleHotels
	default:
		return googleShared
	}
}

// HTTP 429, explicit quota codes and server wait hints are shared.
// A bare RPC 13 or HTTP 503 only establishes a problem with this product.
func googlePause(product googleScope, status int, header string, body []byte, now time.Time) (googleScope, time.Duration) {
	issue := inspectGoogleReply(body)
	headerWait := parseRetryAfterHeader(header, now)
	if status >= 400 || issue.code != 0 || issue.envelope {
		if headerWait > 0 {
			return googleShared, headerWait
		}
		if issue.wait > 0 {
			return googleShared, issue.wait
		}
	}
	switch {
	case status == http.StatusTooManyRequests:
		return googleShared, googleRefusalFloor
	case issue.quota:
		return googleShared, googleRefusalLong
	case status == http.StatusServiceUnavailable:
		return product, googleRefusalFloor
	case status == http.StatusOK && issue.code == 13:
		return product, googleRefusalLong
	default:
		return product, 0
	}
}

// ErrRefused means this Google call was not sent. An earlier refusal on this
// machine is still inside its cooldown.
var ErrRefused = errors.New("google refused further requests until the cooldown ends")

// ErrDeclined means Google rejected this request (HTTP 429, a positive wrb.fr
// status, or a rate-limit error object). The caller must not treat that as a
// cue to call another Google endpoint.
var ErrDeclined = errors.New("google declined the request")

// GoogleCooldownUntil returns the known deadline shared by all Google services.
func (c *Client) GoogleCooldownUntil() time.Time {
	return c.googleCooldownUntil(googleShared)
}

// GoogleFlightsCooldownUntil reports the effective deadline for flight requests.
func (c *Client) GoogleFlightsCooldownUntil() time.Time {
	return c.googleCooldownUntil(googleFlights)
}

// GoogleHotelsCooldownUntil reports the effective deadline for hotel requests.
func (c *Client) GoogleHotelsCooldownUntil() time.Time {
	return c.googleCooldownUntil(googleHotels)
}

// Read the clock independently of the network lock. A queued request for
// another product should not hide a deadline while composing provider status.
func (c *Client) googleCooldownUntil(product googleScope) time.Time {
	until, _ := c.activeDeadline(product, time.Now())
	return until
}

// GoogleRetryInfo returns the effective deadline, remaining whole seconds
// and scope. A cached success never needs this diagnostic.
func (c *Client) GoogleRetryInfo(provider string) (string, int, string) {
	var product googleScope
	switch provider {
	case "google_flights":
		product = googleFlights
	case "google_hotels":
		product = googleHotels
	default:
		return "", 0, ""
	}
	now := time.Now()
	until, scope := c.activeDeadline(product, now)
	if until.IsZero() {
		return "", 0, ""
	}
	at := until.UTC().Add(time.Second - 1).Truncate(time.Second)
	return at.Format(time.RFC3339), int((until.Sub(now) + time.Second - 1) / time.Second), scope.String()
}

func (c *Client) activeDeadline(product googleScope, now time.Time) (time.Time, googleScope) {
	c.deadlineMu.RLock()
	defer c.deadlineMu.RUnlock()
	until, scope := c.refuseUntil[googleShared], googleShared
	if later := c.refuseUntil[product]; later.After(until) {
		until, scope = later, product
	}
	if now.Before(until) {
		return until, scope
	}
	return time.Time{}, scope
}

func (c *Client) extendDeadline(scope googleScope, until time.Time) time.Time {
	c.deadlineMu.Lock()
	defer c.deadlineMu.Unlock()
	if until.After(c.refuseUntil[scope]) {
		c.refuseUntil[scope] = until
	}
	return c.refuseUntil[scope]
}

// WrbStatus prefers an explicit quota (8), then an internal error (13)
// over unrelated status rows preceding them in a multi-frame reply.
func WrbStatus(body []byte) (int, bool) {
	code := inspectGoogleReply(body).code
	return code, code > 0
}

// QuotaRefusal includes the local pause on a bare status 13. The gate keeps
// that estimate separate from a server-provided wait or quota signal.
func QuotaRefusal(status int, body []byte) bool {
	if status == http.StatusTooManyRequests {
		return true
	}
	issue := inspectGoogleReply(body)
	return issue.code == 13 || issue.quota || issue.wait > 0
}

func isGoogleHost(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	return host == "google.com" || strings.HasSuffix(host, ".google.com")
}

// refusalBody is an HTTP 200 that must not be stored as a successful fare:
// a positive wrb.fr status, or an error object in the row's inner JSON.
func refusalBody(body []byte) bool {
	issue := inspectGoogleReply(body)
	return issue.code != 0 || issue.envelope
}

func (c *Client) cacheSuccess(endpoint, payload string, status int, body []byte, ttl time.Duration) {
	if status != http.StatusOK || refusalBody(body) {
		return
	}
	c.setCached(endpoint, payload, body, ttl)
}

// lockPoll is how often a waiting caller retries the in-process and file
// locks. Polling, rather than a blocking wait, lets the caller's context end
// the wait.
const lockPoll = 10 * time.Millisecond

// beginGoogle serializes Google calls on this client and, when a shared
// cooldown file is configured, across processes. release must be called when
// err is nil. A non-zero refusedUntil is the cooldown deadline, still in the
// future: the caller must not dial. err is the context's error if it ended
// while waiting.
func (c *Client) beginGoogle(ctx context.Context, product googleScope) (release func(), refusedUntil time.Time, err error) {
	for !c.googleMu.TryLock() {
		if err := waitPoll(ctx); err != nil {
			return func() {}, time.Time{}, err
		}
	}
	unlockFile, err := lockRefusalDir(ctx, c.refusalDir)
	if err != nil {
		c.googleMu.Unlock()
		return func() {}, time.Time{}, err
	}
	done := func() {
		unlockFile()
		c.googleMu.Unlock()
	}
	now := time.Now()
	c.restoreDeadline(googleShared, now)
	if product != googleShared {
		c.restoreDeadline(product, now)
	}
	if until, _ := c.activeDeadline(product, now); !until.IsZero() {
		done()
		return func() {}, until, nil
	}
	return done, time.Time{}, nil
}

func (c *Client) restoreDeadline(scope googleScope, now time.Time) {
	if deadline, ok := c.readRefusalDeadline(scope); ok && now.Before(deadline) {
		// A deadline further out than the cap can only come from a clock that
		// moved backwards or a damaged file; bound it and store the bound.
		if limit := now.Add(googleRefusalCap); deadline.After(limit) {
			deadline = limit
			if err := c.writeRefusalDeadline(scope, deadline); err != nil {
				slog.Debug("google refusal persist", "error", logredact.Err(err))
			}
		}
		c.extendDeadline(scope, deadline)
	}
}

func waitPoll(ctx context.Context) error {
	t := time.NewTimer(lockPoll)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// lockRefusalDir takes an exclusive cross-process lock on the cooldown
// directory, polling so ctx can end the wait. An empty directory, or any
// failure to create or lock the file, degrades to no cross-process lock: the
// in-process mutex still covers this process, and a lock problem must not
// fail the search.
func lockRefusalDir(ctx context.Context, dir string) (func(), error) {
	if dir == "" {
		return func() {}, nil
	}
	unlock, err := filelock.Lock(ctx, filepath.Join(dir, "google-refusal.lock"))
	if err != nil {
		if ctx.Err() != nil {
			return func() {}, ctx.Err()
		}
		return func() {}, nil
	}
	return unlock, nil
}

// armGoogleRefusal records a cooldown in memory and, when a directory is
// configured, in that directory. A disk failure leaves the in-memory deadline
// in place and does not fail the search.
func (c *Client) armGoogleRefusal(scope googleScope, wait time.Duration) {
	if wait <= 0 {
		wait = googleRefusalFloor
	}
	until := time.Now().Add(wait)
	if disk, ok := c.readRefusalDeadline(scope); ok && disk.After(until) {
		until = disk
	}
	until = c.extendDeadline(scope, until)
	if err := c.writeRefusalDeadline(scope, until); err != nil {
		slog.Debug("google refusal persist", "error", logredact.Err(err))
	}
}

func defaultRefusalDir() string {
	// Under go test the cooldown stays in memory. Packages run in parallel on
	// one machine with one home folder, so a shared file let one test's
	// refusal fail unrelated tests and wrote into the developer's real cache
	// (MIK-8095). Tests that exercise the file set refusalDir explicitly.
	if testing.Testing() {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".trvl", "cache")
}

func (c *Client) refusalPath(scope googleScope) string {
	if c.refusalDir == "" {
		return ""
	}
	// Continue reading the old global file, including deadlines from .7.
	name := googleRefusalFilename
	switch scope {
	case googleFlights:
		name += "-flights"
	case googleHotels:
		name += "-hotels"
	}
	return filepath.Join(c.refusalDir, name)
}

func (c *Client) readRefusalDeadline(scope googleScope) (time.Time, bool) {
	path := c.refusalPath(scope)
	if path == "" {
		return time.Time{}, false
	}
	raw, err := os.ReadFile(path) // #nosec G304 -- path is the fixed name under the client's own refusal directory
	if err != nil {
		return time.Time{}, false
	}
	deadline, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(raw)))
	if err != nil {
		return time.Time{}, false
	}
	return deadline, true
}

func (c *Client) writeRefusalDeadline(scope googleScope, until time.Time) error {
	path := c.refusalPath(scope)
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(c.refusalDir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(until.Format(time.RFC3339Nano)), 0o600)
}

// capSeconds converts a positive hint in seconds, comparing before
// multiplying so a huge value cannot overflow time.Duration and wrap small.
func capSeconds(secs int) time.Duration {
	if secs >= int(googleRefusalCap/time.Second) {
		return googleRefusalCap
	}
	return time.Duration(secs) * time.Second
}

func capRefusal(d time.Duration) time.Duration {
	if d > googleRefusalCap {
		return googleRefusalCap
	}
	return d
}

// parseRetryAfterHeader parses one Retry-After value. The providers package
// helper is not used here: it caps every hint at 60s, which would clip the
// cooldown this gate is for. Empty, non-positive, past, and unparseable
// values return 0 so the caller can apply its own default.
func parseRetryAfterHeader(value string, now time.Time) time.Duration {
	v := strings.TrimSpace(value)
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil {
		if secs <= 0 {
			return 0
		}
		return capSeconds(secs)
	}
	when, err := http.ParseTime(v)
	if err != nil || !when.After(now) {
		return 0
	}
	return capRefusal(when.Sub(now))
}

func wrbRows(body []byte) [][]any {
	stripped := StripAntiXSSI(body)
	if len(stripped) == 0 {
		return nil
	}
	if rows := wrbRowsFromJSON(stripped); len(rows) > 0 {
		return rows
	}
	var rows [][]any
	for _, line := range strings.Split(string(stripped), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "[") {
			continue
		}
		rows = append(rows, wrbRowsFromJSON([]byte(line))...)
	}
	return rows
}

func wrbRowsFromJSON(raw []byte) [][]any {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil
	}
	var rows [][]any
	collectWrbRows(v, &rows)
	return rows
}

func collectWrbRows(v any, rows *[][]any) {
	arr, ok := v.([]any)
	if !ok || len(arr) == 0 {
		return
	}
	if s, ok := arr[0].(string); ok && s == "wrb.fr" {
		*rows = append(*rows, arr)
		return
	}
	for _, el := range arr {
		collectWrbRows(el, rows)
	}
}

func asInt(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		return int(n), true
	case int:
		return n, true
	case json.Number:
		i, err := n.Int64()
		if err != nil {
			return 0, false
		}
		return int(i), true
	default:
		return 0, false
	}
}
