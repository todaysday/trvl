package providers

import (
	"bufio"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/MikkoParkkola/trvl/internal/logredact"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

const (
	healthLogMaxBytes = 1 * 1024 * 1024 // 1 MB rotate threshold
	healthLogBufSize  = 256             // channel buffer
	healthFreshWindow = 24 * time.Hour
)

var healthSecretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(authorization:\s*bearer\s+)[^\s,;]+`),
	regexp.MustCompile(`(?i)\b(bearer\s+)[A-Za-z0-9._~+/\-]+=*`),
	regexp.MustCompile(`(?i)([?&][^=\s&]*(?:api[_-]?key|token|secret|password|auth|session|csrf)[^=\s&]*=)[^&\s]+`),
	regexp.MustCompile(`(?i)\b([A-Za-z0-9_.-]*(?:api[_-]?key|token|secret|password|auth|session|csrf)[A-Za-z0-9_.-]*\s*[:=]\s*)[^\s,;&]+`),
}

// HealthEntry records a single external provider API call outcome.
type HealthEntry struct {
	Timestamp string `json:"ts"`
	Provider  string `json:"provider"`
	// Operation is "search", "preflight", or "auth".
	Operation string `json:"op"`
	// Status is "ok", "partial", "error", "timeout", or "circuit_broken".
	Status    string `json:"status"`
	LatencyMs int64  `json:"latency_ms"`
	Results   int    `json:"results,omitempty"`
	Error     string `json:"error,omitempty"`
	// ErrorClass is a stable root-cause category such as RATE_LIMITED,
	// TLS_TIMEOUT, or CIRCUIT_BROKEN. HintCode is retained for older readers.
	ErrorClass string `json:"error_class,omitempty"`
	HintCode   string `json:"hint_code,omitempty"` // typed root-cause code when status != "ok"
}

// observedStatus interprets older partial observations without rewriting
// the on-disk journal. A timeout must remain a timeout.
func (e HealthEntry) observedStatus() string {
	if e.Status == "error" && healthErrorClass(e) == "partial" {
		return "partial"
	}
	return e.Status
}

// timedOut is independent of the final outcome. Older partial observations
// may have only a deadline or a sanitized MCP tool error. Do not guess
// from the result count, a generic TLS hint or a redacted page limit.
func (e HealthEntry) timedOut(status string) bool {
	if status != "partial" {
		return status == "timeout"
	}
	switch healthErrorClass(e) {
	case "timeout":
		return true
	case "", "partial":
		msg := strings.TrimSpace(e.Error)
		switch msg {
		case "timeout", "deadline exceeded", "context deadline exceeded", "provider timeout":
			return true
		}
		return strings.HasSuffix(msg, ": context deadline exceeded") ||
			(strings.HasPrefix(msg, "MCP tool ") && strings.HasSuffix(msg, " failed: provider timeout"))
	default:
		return false
	}
}

// ProviderHealth is the per-provider aggregate computed by HealthSummary.
type ProviderHealth struct {
	Provider       string  `json:"provider"`
	LastStatus     string  `json:"last_status"`
	LastOperation  string  `json:"last_operation,omitempty"`
	TotalCalls     int     `json:"total_calls"`
	SuccessCount   int     `json:"success_count"`
	PartialCount   int     `json:"partial_count"`
	ErrorCount     int     `json:"error_count"`
	TimeoutCount   int     `json:"timeout_count"`
	SuccessRate    float64 `json:"success_rate"` // Complete responses only.
	UsableRate     float64 `json:"usable_rate"`  // Includes partial responses with results.
	AvgLatencyMs   int64   `json:"avg_latency_ms"`
	TotalResults   int     `json:"total_results"`
	AvgResults     float64 `json:"avg_results"`
	LastResults    int     `json:"last_results"`
	LastSeen       string  `json:"last_seen,omitempty"`
	LastSuccess    string  `json:"last_success,omitempty"`
	LastFailure    string  `json:"last_failure,omitempty"`
	Freshness      string  `json:"freshness"`
	LastError      string  `json:"last_error,omitempty"`
	LastErrorClass string  `json:"last_error_class,omitempty"`
	LastHintCode   string  `json:"last_hint_code,omitempty"` // most recent root-cause code for failures

	// These counts span the timeout and partial outcomes. TimeoutCount
	// above continues to count only calls with a final timeout status.
	TimeoutWithResultsCount    int `json:"timeout_with_results_count"`
	TimeoutWithoutResultsCount int `json:"timeout_without_results_count"`
}

// healthWriter is the package-level singleton that owns the write goroutine.
var (
	healthCh   chan HealthEntry
	healthOnce sync.Once
)

// HealthLogDir returns ~/.trvl, creating it if needed.
// It is exported so MCP tool handlers can locate the health log without
// importing an additional package.
func HealthLogDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(home, ".trvl")
	return dir, os.MkdirAll(dir, 0o700)
}

// healthLogDir is the unexported alias used internally.
func healthLogDir() (string, error) { return HealthLogDir() }

// startHealthWriter initialises the background goroutine once.
func startHealthWriter() {
	healthOnce.Do(func() {
		healthCh = make(chan HealthEntry, healthLogBufSize)
		go runHealthWriter(healthCh)
	})
}

// runHealthWriter consumes from ch and appends JSONL to ~/.trvl/health.jsonl,
// rotating when the file exceeds healthLogMaxBytes.
func runHealthWriter(ch <-chan HealthEntry) {
	for entry := range ch {
		if err := appendHealthEntry(entry); err != nil {
			slog.Warn("health_log: write failed", "error", logredact.Err(err))
		}
	}
}

// appendHealthEntry writes a single JSONL line, rotating first if needed.
func appendHealthEntry(entry HealthEntry) error {
	dir, err := healthLogDir()
	if err != nil {
		return err
	}
	path := filepath.Join(dir, "health.jsonl")

	// Rotate if the file is too large.
	if info, statErr := os.Stat(path); statErr == nil && info.Size() >= healthLogMaxBytes {
		rotated := path + ".1"
		// Best-effort rename — ignore errors (e.g. Windows rename-over-existing).
		_ = os.Rename(path, rotated)
	}

	// #nosec G304 -- path is fixed health.jsonl in trvl's owner-only provider
	// state directory.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	line, err := json.Marshal(sanitizeHealthEntry(entry))
	if err != nil {
		return err
	}
	_, err = f.Write(append(line, '\n'))
	return err
}

// LogHealth enqueues a health entry for async writing. It is non-blocking:
// if the channel is full the entry is silently dropped to avoid slowing
// down the provider search path.
func LogHealth(entry HealthEntry) {
	startHealthWriter()
	if entry.Timestamp == "" {
		entry.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	entry = sanitizeHealthEntry(entry)
	select {
	case healthCh <- entry:
	default:
		// channel full — drop silently
	}
}

func sanitizeHealthEntry(entry HealthEntry) HealthEntry {
	entry.Error = redactHealthText(entry.Error)
	if entry.ErrorClass == "" {
		entry.ErrorClass = entry.HintCode
	}
	return entry
}

func redactHealthText(s string) string {
	// logredact.Text FIRST, because it is the rule that removes the URL. The
	// patterns below only strip credential-SHAPED parameters -- api_key, token,
	// session -- and leave the host, path, and every ordinary query parameter
	// standing. For a provider error that is the user's journey: from, to, date,
	// passengers, in the clear.
	//
	// This one matters more than a log line. Health entries are marshalled to
	// ~/.trvl/health.jsonl and kept, so an unredacted error here is user journey
	// data at rest on disk, surviving the session that produced it -- which is
	// the half of #531 a log-level rule cannot reach.
	//
	// The credential patterns still run afterwards: Text replaces whole URLs
	// with a fingerprint, and a bare "Authorization: Bearer ..." in an upstream
	// message is not inside a URL. Neither rule subsumes the other.
	//
	// Raised by adversarial second-opinion review; verified at the source by
	// reading what sanitizeHealthEntry actually removed, which was not this.
	s = logredact.Text(s)
	for _, pattern := range healthSecretPatterns {
		s = pattern.ReplaceAllString(s, "${1}<redacted>")
	}
	return s
}

// ReadHealthLog reads the last N entries from the health log in dir.
// dir is the ~/.trvl directory (or an override for tests).
// If last <= 0 all entries are returned.
func ReadHealthLog(dir string, last int) ([]HealthEntry, error) {
	path := filepath.Join(dir, "health.jsonl")
	// #nosec G304 -- filename is fixed; dir is trvl's state directory or an
	// explicit local test override.
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer func() { _ = f.Close() }()

	var entries []HealthEntry
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var e HealthEntry
		if err := json.Unmarshal(line, &e); err != nil {
			continue // skip malformed lines
		}
		e = sanitizeHealthEntry(e)
		entries = append(entries, e)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}

	if last > 0 && len(entries) > last {
		entries = entries[len(entries)-last:]
	}
	return entries, nil
}

// HealthSummary reads the health log from dir and returns per-provider
// aggregate statistics.
func HealthSummary(dir string) map[string]ProviderHealth {
	summary, _ := ReadHealthSummary(dir)
	return summary
}

// ReadHealthSummary keeps status, result counts and timing on the same
// journal snapshot. Only active providers belong in the operational view.
func ReadHealthSummary(dir string) (map[string]ProviderHealth, error) {
	entries, err := ReadHealthLog(dir, 0)
	if err != nil || len(entries) == 0 {
		return map[string]ProviderHealth{}, err
	}

	type agg struct {
		total          int
		successes      int
		partials       int
		usable         int
		errors         int
		timeouts       int
		latSum         int64
		totalResults   int
		lastResults    int
		lastResponse   time.Time
		lastStatus     string
		lastOperation  string
		lastSeen       time.Time
		lastSuccess    time.Time
		lastFailure    time.Time
		lastErr        string
		lastErrorClass string
		lastHintCode   string

		timeoutsWithResults    int
		timeoutsWithoutResults int
	}
	m := make(map[string]*agg)

	for _, e := range entries {
		if sources.Retired(e.Provider) {
			continue
		}
		a, ok := m[e.Provider]
		if !ok {
			a = &agg{}
			m[e.Provider] = a
		}
		a.total++
		a.latSum += e.LatencyMs
		ts, hasTS := parseHealthTimestamp(e.Timestamp)
		status := e.observedStatus()
		if e.timedOut(status) {
			if e.Results > 0 {
				a.timeoutsWithResults++
			} else {
				a.timeoutsWithoutResults++
			}
		}
		if !ts.Before(a.lastSeen) {
			a.lastSeen = ts
			a.lastStatus = status
			a.lastOperation = e.Operation
		}
		switch status {
		case "ok", "partial":
			a.totalResults += e.Results
			if !ts.Before(a.lastResponse) {
				a.lastResults = e.Results
				a.lastResponse = ts
			}
			if status == "partial" {
				a.partials++
			} else {
				a.successes++
				if hasTS && ts.After(a.lastSuccess) {
					a.lastSuccess = ts
				}
			}
			if status == "ok" || e.Results > 0 {
				a.usable++
			}
		default:
			if status == "timeout" {
				a.timeouts++
			} else {
				a.errors++
			}
			if ts.Before(a.lastFailure) {
				continue
			}
			a.lastFailure = ts
			if e.Error != "" {
				a.lastErr = e.Error
			}
			if code := healthErrorClass(e); code != "" {
				a.lastErrorClass = code
				a.lastHintCode = code
			}
		}
	}

	result := make(map[string]ProviderHealth, len(m))
	now := time.Now().UTC()
	for provider, a := range m {
		// Each aggregate was created for at least one observed call.
		avgLat := a.latSum / int64(a.total)
		rate := float64(a.successes) / float64(a.total)
		var avgResults float64
		if samples := a.successes + a.partials; samples > 0 {
			avgResults = float64(a.totalResults) / float64(samples)
		}
		result[provider] = ProviderHealth{
			Provider:       provider,
			LastStatus:     a.lastStatus,
			LastOperation:  a.lastOperation,
			TotalCalls:     a.total,
			SuccessCount:   a.successes,
			PartialCount:   a.partials,
			ErrorCount:     a.errors,
			TimeoutCount:   a.timeouts,
			SuccessRate:    rate,
			UsableRate:     float64(a.usable) / float64(a.total),
			AvgLatencyMs:   avgLat,
			TotalResults:   a.totalResults,
			AvgResults:     avgResults,
			LastResults:    a.lastResults,
			LastSeen:       formatHealthTime(a.lastSeen),
			LastSuccess:    formatHealthTime(a.lastSuccess),
			LastFailure:    formatHealthTime(a.lastFailure),
			Freshness:      healthFreshness(a.lastSeen, now),
			LastError:      a.lastErr,
			LastErrorClass: a.lastErrorClass,
			LastHintCode:   a.lastHintCode,

			TimeoutWithResultsCount:    a.timeoutsWithResults,
			TimeoutWithoutResultsCount: a.timeoutsWithoutResults,
		}
	}
	return result, nil
}

func healthErrorClass(e HealthEntry) string {
	if e.ErrorClass != "" {
		return e.ErrorClass
	}
	return e.HintCode
}

func parseHealthTimestamp(raw string) (time.Time, bool) {
	if raw == "" {
		return time.Time{}, false
	}
	ts, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, false
	}
	return ts.UTC(), true
}

func formatHealthTime(ts time.Time) string {
	if ts.IsZero() {
		return ""
	}
	return ts.UTC().Format(time.RFC3339)
}

func healthFreshness(lastSeen, now time.Time) string {
	if lastSeen.IsZero() {
		return "unknown"
	}
	if now.Sub(lastSeen) > healthFreshWindow {
		return "stale"
	}
	return "fresh"
}
