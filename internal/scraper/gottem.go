// Package scraper provides an internal, bounded client for Gottem's free-only
// fetch command. Site adapters still own URL construction and content parsing.
package scraper

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/MikkoParkkola/trvl/internal/safeexec"
)

const (
	DefaultBinary           = "/usr/local/bin/gottem"
	DefaultQuotaConfig      = "/data/gottem/quotas.toml"
	DefaultMaxResponseBytes = 4 << 20
	jsonOverheadBytes       = 1 << 20
	maxTimeout              = 5 * time.Minute
)

// Every Client in this Go process shares the same four child-process slots.
// Gottem's durable ledger separately serializes reservations across processes.
var processSlots = make(chan struct{}, 4)

// Config is private operator configuration, never derived from a tool result.
// No arbitrary extra arguments, paid-mode switch, target headers or shell exist.
type Config struct {
	Binary                 string
	RoutesConfig           string
	QuotaConfig            string
	QuotaState             string
	DomainState            string
	DomainFailureThreshold uint32
	AllowedHosts           []string
	Routes                 []string // Empty uses the explicit order in the quota file.
	EnvFrom                []string // Named provider variables, read at dispatch time.
	Timeout                time.Duration
	MaxResponseBytes       int
	MaxAttempts            int
}

type Request struct {
	URL                     string
	Expect                  string // html, json or auto
	RequireJS               bool
	AllowSameOriginRedirect bool
	RequiredMarkers         []string
}

// Report retains every attempted/skipped route even when Gottem exits nonzero.
// Content and provider diagnostics are data; do not log this whole structure.
type Report struct {
	SchemaVersion    int         `json:"schema_version"`
	OK               bool        `json:"ok"`
	URL              string      `json:"url"`
	Route            string      `json:"route,omitempty"`
	Provider         string      `json:"provider,omitempty"`
	HTTPStatus       *int        `json:"http_status,omitempty"`
	ContentType      string      `json:"content_type,omitempty"`
	ContentOrigin    string      `json:"content_origin,omitempty"`
	Content          *string     `json:"content,omitempty"`
	ElapsedMS        uint64      `json:"elapsed_ms"`
	BudgetSpentMilli uint64      `json:"budget_spent_milli"`
	Attempts         []Attempt   `json:"attempts"`
	Error            *Diagnostic `json:"error,omitempty"`
}

type Attempt struct {
	Route           string        `json:"route"`
	Provider        string        `json:"provider,omitempty"`
	Account         string        `json:"account,omitempty"`
	Status          string        `json:"status"`
	Dispatched      bool          `json:"dispatched"`
	ElapsedMS       uint64        `json:"elapsed_ms"`
	HTTPStatus      *int          `json:"http_status,omitempty"`
	Usage           *Usage        `json:"usage,omitempty"`
	CostMilli       uint64        `json:"cost_milli"`
	CostActualUnits *float64      `json:"cost_actual_units,omitempty"`
	CostActualUnit  string        `json:"cost_actual_unit,omitempty"`
	DomainHealth    *DomainHealth `json:"domain_health,omitempty"`
	Error           *Diagnostic   `json:"error,omitempty"`
}

type DomainHealth struct {
	Blocked             bool   `json:"blocked"`
	ConsecutiveFailures uint64 `json:"consecutive_failures"`
	FailureThreshold    uint32 `json:"failure_threshold"`
}

type Usage struct {
	Account   string  `json:"account"`
	Provider  string  `json:"provider"`
	Amount    float64 `json:"amount"`
	Unit      string  `json:"unit"`
	Confirmed bool    `json:"confirmed"`
	Reserved  float64 `json:"reserved"`
	Remaining float64 `json:"remaining"`
	ResetAt   *string `json:"reset_at"`
}

type Diagnostic struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Error intentionally excludes URLs, process arguments, stderr and report
// messages. Inspect Report.Attempts for quota/provider outcomes, not market data.
type Error struct {
	Code  string
	cause error
}

func (e *Error) Error() string { return "Gottem fetch failed (" + safeCode(e.Code) + ")" }
func (e *Error) Unwrap() error { return e.cause }

type Client struct {
	config  Config
	hosts   map[string]bool
	lookup  func(context.Context, string) ([]netip.Addr, error)
	command func(context.Context, string, []string) (*exec.Cmd, context.CancelFunc)
}

func New(config Config) (*Client, error) {
	if config.Binary == "" {
		config.Binary = DefaultBinary
	}
	if config.QuotaConfig == "" {
		config.QuotaConfig = DefaultQuotaConfig
	}
	if config.QuotaState == "" {
		config.QuotaState = filepath.Join(filepath.Dir(config.QuotaConfig), "quota-state.json")
	}
	if config.DomainState == "" {
		config.DomainState = filepath.Join(filepath.Dir(config.QuotaConfig), "domain-state.json")
	}
	if config.DomainFailureThreshold == 0 {
		config.DomainFailureThreshold = 3
	}
	if config.Timeout == 0 {
		config.Timeout = time.Minute
	}
	if config.MaxResponseBytes == 0 {
		config.MaxResponseBytes = DefaultMaxResponseBytes
	}
	if config.MaxAttempts == 0 {
		config.MaxAttempts = 6
	}
	if config.Timeout < time.Millisecond || config.Timeout > maxTimeout ||
		config.MaxResponseBytes < 1 || config.MaxResponseBytes > DefaultMaxResponseBytes ||
		config.MaxAttempts < 1 || config.MaxAttempts > 128 ||
		config.DomainFailureThreshold > 100 ||
		len(config.AllowedHosts) == 0 || len(config.AllowedHosts) > 128 ||
		len(config.Routes) > 128 || len(config.EnvFrom) > 128 {
		return nil, &Error{Code: "invalid_config"}
	}
	for _, path := range []string{config.Binary, config.QuotaConfig, config.QuotaState, config.DomainState, config.RoutesConfig} {
		if path != "" && (!filepath.IsAbs(path) || strings.ContainsAny(path, "\x00\r\n")) {
			return nil, &Error{Code: "invalid_config"}
		}
	}
	hosts := make(map[string]bool, len(config.AllowedHosts))
	for _, host := range config.AllowedHosts {
		if !publicHostname(host) {
			return nil, &Error{Code: "invalid_config"}
		}
		hosts[strings.ToLower(host)] = true
	}
	seen := make(map[string]bool)
	for _, route := range config.Routes {
		if !identifier(route, 128) || seen[route] {
			return nil, &Error{Code: "invalid_config"}
		}
		seen[route] = true
	}
	for _, name := range config.EnvFrom {
		if !envName(name) || gatewayVariable(name) {
			return nil, &Error{Code: "invalid_config"}
		}
	}
	config.AllowedHosts = slices.Clone(config.AllowedHosts)
	config.Routes = slices.Clone(config.Routes)
	config.EnvFrom = slices.Clone(config.EnvFrom)
	return &Client{config: config, hosts: hosts, lookup: func(ctx context.Context, host string) ([]netip.Addr, error) {
		return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	}, command: func(ctx context.Context, binary string, args []string) (*exec.Cmd, context.CancelFunc) {
		// safeexec.Command uses exec.CommandContext with an argv vector. On the
		// Linux deployment it also detaches the terminal and cancels the group.
		cmd, _, cancel := safeexec.Command(ctx, maxTimeout, binary, args...)
		return cmd, cancel
	}}, nil
}

// Fetch never retries or chooses scraping providers itself. A valid empty JSON
// source document is success; missing configuration, denial and exhausted quota
// are explicit errors with the original attempt report.
func (c *Client) Fetch(parent context.Context, request Request) (Report, error) {
	target, err := c.target(request)
	if err != nil {
		return Report{}, err
	}
	ctx, cancel := context.WithTimeout(parent, c.config.Timeout)
	defer cancel()
	select {
	case processSlots <- struct{}{}:
		defer func() { <-processSlots }()
	case <-ctx.Done():
		return Report{}, contextError(ctx.Err())
	}
	dnsCtx, dnsCancel := context.WithTimeout(ctx, 5*time.Second)
	addresses, lookupErr := c.lookup(dnsCtx, target.Hostname())
	dnsCancel()
	if ctx.Err() != nil {
		return Report{}, contextError(ctx.Err())
	}
	if lookupErr != nil || len(addresses) == 0 {
		if errors.Is(lookupErr, context.DeadlineExceeded) || errors.Is(lookupErr, context.Canceled) {
			return Report{}, contextError(lookupErr)
		}
		return Report{}, &Error{Code: "dns_failed"}
	}
	for _, address := range addresses {
		if !publicAddress(address) {
			return Report{}, &Error{Code: "access_denied"}
		}
	}
	if request.Expect == "" {
		request.Expect = "auto"
	}
	remaining := time.Until(deadline(ctx)).Milliseconds()
	if remaining < 1 {
		return Report{}, contextError(context.DeadlineExceeded)
	}
	args := []string{}
	if c.config.RoutesConfig != "" {
		args = append(args, "--config", c.config.RoutesConfig)
	}
	args = append(args, "fetch", target.String(), "--free-only",
		"--quota-config", c.config.QuotaConfig, "--quota-state", c.config.QuotaState,
		"--domain-state", c.config.DomainState,
		"--domain-failure-threshold", strconv.FormatUint(uint64(c.config.DomainFailureThreshold), 10),
		"--allow-host", strings.Join(c.config.AllowedHosts, ","),
		"--timeout-ms", strconv.FormatInt(remaining, 10),
		"--max-response-bytes", strconv.Itoa(c.config.MaxResponseBytes),
		"--max-attempts", strconv.Itoa(c.config.MaxAttempts), "--expect", request.Expect)
	if len(c.config.Routes) > 0 {
		args = append(args, "--routes", strings.Join(c.config.Routes, ","))
	}
	if request.RequireJS {
		args = append(args, "--require-js")
	}
	if request.AllowSameOriginRedirect {
		args = append(args, "--allow-same-origin-redirect")
	}
	for _, marker := range request.RequiredMarkers {
		args = append(args, "--must-contain", marker)
	}
	processCtx, stop := context.WithCancel(ctx)
	defer stop()
	cmd, release := c.command(processCtx, c.config.Binary, args)
	defer release()
	stdout := &boundedOutput{limit: c.config.MaxResponseBytes + jsonOverheadBytes, cancel: stop}
	cmd.Env = childEnvironment(c.config.EnvFrom)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, stdout, io.Discard
	cmd.WaitDelay = time.Second
	runErr := cmd.Run()
	if stdout.exceeded {
		return Report{}, &Error{Code: "response_too_large"}
	}
	report, parseErr := decodeReport(stdout.Bytes(), c.config.MaxResponseBytes)
	if ctx.Err() != nil {
		return report, contextError(ctx.Err())
	}
	if errors.Is(runErr, os.ErrNotExist) || errors.Is(runErr, os.ErrPermission) {
		return report, &Error{Code: "not_configured"}
	}
	if parseErr != nil {
		return report, &Error{Code: "invalid_response"}
	}
	if !report.OK {
		return report, &Error{Code: safeCode(report.Error.Code)}
	}
	if runErr != nil {
		return report, &Error{Code: "process_error"}
	}
	if !sameTarget(report.URL, target) || !validContent(report, request) {
		return report, &Error{Code: "invalid_response"}
	}
	return report, nil
}

func deadline(ctx context.Context) time.Time { value, _ := ctx.Deadline(); return value }

func contextError(cause error) error {
	code := "cancelled"
	if errors.Is(cause, context.DeadlineExceeded) {
		code = "timeout"
	}
	return &Error{Code: code, cause: cause}
}

func decodeReport(data []byte, maxBytes int) (Report, error) {
	var report Report
	type plain Report
	wire := struct {
		*plain
		OK *bool `json:"ok"`
	}{plain: (*plain)(&report)}
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&wire); err != nil {
		return report, err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return report, errors.New("invalid envelope")
	}
	if report.SchemaVersion != 1 || wire.OK == nil || report.Attempts == nil || len(report.Attempts) > 128 {
		return report, errors.New("invalid envelope")
	}
	report.OK = *wire.OK
	if !report.OK && (report.Error == nil || report.Error.Code == "") {
		return report, errors.New("missing failure")
	}
	if report.OK && (report.Error != nil || report.Content == nil || len(*report.Content) > maxBytes ||
		report.Route == "" || report.Provider == "" || report.HTTPStatus == nil ||
		*report.HTTPStatus < 200 || *report.HTTPStatus > 299 || len(report.Attempts) == 0) {
		return report, errors.New("invalid success")
	}
	return report, nil
}

func validContent(report Report, request Request) bool {
	if report.Content == nil {
		return false
	}
	switch report.ContentType {
	case "application/json":
		if request.Expect == "html" || !json.Valid([]byte(*report.Content)) {
			return false
		}
	case "text/html":
		if request.Expect == "json" || !strings.HasPrefix(strings.TrimSpace(*report.Content), "<") {
			return false
		}
	default:
		return false
	}
	for _, marker := range request.RequiredMarkers {
		if !strings.Contains(*report.Content, marker) {
			return false
		}
	}
	return true
}

func (c *Client) target(request Request) (*url.URL, error) {
	fail := func() (*url.URL, error) { return nil, &Error{Code: "invalid_input"} }
	if len(request.URL) > 8192 || strings.IndexFunc(request.URL, unicode.IsControl) >= 0 ||
		(request.Expect != "" && request.Expect != "auto" && request.Expect != "html" && request.Expect != "json") ||
		len(request.RequiredMarkers) > 32 {
		return fail()
	}
	for _, marker := range request.RequiredMarkers {
		if marker == "" || len(marker) > 4096 || strings.ContainsRune(marker, 0) {
			return fail()
		}
	}
	u, err := url.Parse(request.URL)
	if err != nil || u.Opaque != "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") ||
		!publicHostname(u.Hostname()) || !c.hosts[strings.ToLower(u.Hostname())] ||
		(u.Port() != "" && u.Port() != "80" && u.Port() != "443") {
		return fail()
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return fail()
	}
	for key := range query {
		if sensitiveQuery(key) {
			return fail()
		}
	}
	u.Fragment, u.RawFragment = "", ""
	return u, nil
}

func publicHostname(host string) bool {
	if len(host) > 253 || !strings.Contains(host, ".") || strings.HasSuffix(host, ".") {
		return false
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return false
	}
	allNumeric := true
	for _, label := range strings.Split(strings.ToLower(host), ".") {
		if label == "" || len(label) > 63 || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return false
		}
		for _, ch := range label {
			if !(ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || ch == '-') {
				return false
			}
		}
		base := 10
		numeric := label
		if strings.HasPrefix(label, "0x") {
			base, numeric = 16, label[2:]
		}
		_, err := strconv.ParseUint(numeric, base, 64)
		allNumeric = allNumeric && err == nil
	}
	if allNumeric {
		return false
	}
	for _, suffix := range []string{".localhost", ".local", ".internal", ".home", ".lan", ".invalid", ".test"} {
		if strings.HasSuffix(strings.ToLower(host), suffix) {
			return false
		}
	}
	return true
}

var nonpublicPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

func publicAddress(address netip.Addr) bool {
	address = address.Unmap()
	if !address.IsValid() || !address.IsGlobalUnicast() || address.IsPrivate() || address.IsLoopback() || address.IsLinkLocalUnicast() {
		return false
	}
	if address.Is6() && !netip.MustParsePrefix("2000::/3").Contains(address) {
		return false
	}
	for _, prefix := range nonpublicPrefixes {
		if prefix.Contains(address) {
			return false
		}
	}
	return true
}

func sameTarget(value string, expected *url.URL) bool {
	actual, err := url.Parse(value)
	if err != nil || actual.User != nil {
		return false
	}
	path := func(u *url.URL) string {
		if u.EscapedPath() == "" {
			return "/"
		}
		return u.EscapedPath()
	}
	port := func(u *url.URL) string {
		if u.Port() != "" {
			return u.Port()
		}
		if u.Scheme == "https" {
			return "443"
		}
		return "80"
	}
	return actual.Scheme == expected.Scheme && strings.EqualFold(actual.Hostname(), expected.Hostname()) &&
		port(actual) == port(expected) && path(actual) == path(expected) && actual.Query().Encode() == expected.Query().Encode()
}

func sensitiveQuery(key string) bool {
	key = strings.ReplaceAll(strings.ToLower(key), "-", "_")
	switch key {
	case "token", "access_token", "refresh_token", "api_key", "apikey", "auth", "authorization",
		"password", "passwd", "secret", "client_secret", "cookie", "session", "sessionid", "session_id", "sid", "signature", "sig":
		return true
	}
	return strings.HasPrefix(key, "x_amz_") || strings.HasPrefix(key, "x_goog_")
}

func identifier(value string, limit int) bool {
	if value == "" || len(value) > limit {
		return false
	}
	for _, ch := range value {
		if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '.' || ch == '_' || ch == '-') {
			return false
		}
	}
	return true
}

func envName(value string) bool {
	return identifier(value, 128) && !strings.ContainsAny(value, ".-") && !(value[0] >= '0' && value[0] <= '9')
}

func gatewayVariable(name string) bool {
	name = strings.ToUpper(name)
	return strings.HasPrefix(name, "GITHUB_") || strings.HasPrefix(name, "OAUTH_") ||
		strings.HasPrefix(name, "JWT_") || strings.HasPrefix(name, "TRVL_MCP_")
}

func childEnvironment(names []string) []string {
	base := []string{"PATH", "HOME", "TMPDIR", "TEMP", "TMP", "LANG", "LC_ALL", "SYSTEMROOT", "SSL_CERT_FILE", "SSL_CERT_DIR"}
	var env []string
	seen := make(map[string]bool)
	for _, name := range append(base, names...) {
		if !seen[name] {
			if value, ok := os.LookupEnv(name); ok {
				env = append(env, name+"="+value)
			}
			seen[name] = true
		}
	}
	return env
}

func safeCode(code string) string {
	switch code {
	case "not_configured", "invalid_config", "invalid_input", "invalid_response", "process_error",
		"response_too_large", "dns_failed", "quota_unknown", "quota_exhausted", "paid_disabled",
		"budget_exhausted", "all_routes_exhausted", "access_denied", "unsupported", "invalid_content",
		"provider_error", "cancelled", "timeout":
		return code
	}
	return "provider_error"
}

type boundedOutput struct {
	buffer   bytes.Buffer
	limit    int
	exceeded bool
	cancel   context.CancelFunc
}

func (b *boundedOutput) Bytes() []byte { return b.buffer.Bytes() }

func (b *boundedOutput) Write(data []byte) (int, error) {
	if len(data) > b.limit-b.buffer.Len() {
		n, _ := b.buffer.Write(data[:max(0, b.limit-b.buffer.Len())])
		b.exceeded = true
		b.cancel()
		return n, io.ErrShortWrite
	}
	return b.buffer.Write(data)
}

// ProviderEnvironment lists the provider credentials shared by free-only fetches.
func ProviderEnvironment() []string {
	var names []string
	for _, name := range []string{
		"DECODO_API_KEY", "ZENROWS_API_KEY", "SCRAPERAPI_KEY", "SCRAPINGANT_API_KEY", "SCRAPEDO_API_KEY", "SCRAPEOPS_API_KEY",
		"BRIGHTDATA_TOKEN", "CONTEXT_DEV_API_KEY", "SCRAPFLY_API_KEY", "HASDATA_API_KEY", "SCRAPINGDOG_API_KEY",
		"SCRAPENINJA_APIROAD_KEY", "WEBSCRAPINGAI_API_KEY", "ZENSCRAPE_API_KEY", "SCRAPESTACK_API_KEY", "FIRECRAWL_API_KEY",
		"BROWSERLESS_TOKEN", "MICROLINK_API_KEY", "PHANTOMJSCLOUD_API_KEY", "CRAWL4AI_API_KEY", "TAVILY_API_KEY", "TINYFISH_API_KEY", "EXA_API_KEY",
	} {
		names = append(names, name, name+"_FILE")
	}
	return names
}
