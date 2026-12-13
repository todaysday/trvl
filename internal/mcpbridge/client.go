// Package mcpbridge is the shared, bounded MCP transport for TravelMCP sources.
// Protocol negotiation, sessions, SSE and stdio framing belong to the official SDK.
package mcpbridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const MaxResponseBytes = 16 << 20

// Config is operator-controlled configuration, never populated from a tool result.
type Config struct {
	Command        string            `json:"command,omitempty"`
	Args           []string          `json:"args,omitempty"`
	URL            string            `json:"url,omitempty"`
	Transport      string            `json:"transport,omitempty"`
	Env            map[string]string `json:"env,omitempty"`
	EnvFrom        []string          `json:"env_from,omitempty"`
	Headers        map[string]string `json:"headers,omitempty"`
	HeadersEnv     map[string]string `json:"headers_env,omitempty"`
	TimeoutSeconds int               `json:"timeout_seconds,omitempty"`
}

func (c Config) Timeout() time.Duration {
	if c.TimeoutSeconds > 0 && c.TimeoutSeconds <= 180 {
		return time.Duration(c.TimeoutSeconds) * time.Second
	}
	return 90 * time.Second
}

type Client struct {
	session *mcp.ClientSession
	tools   map[string]*mcp.Tool
}

// Open starts one session for a logical search (including its polls/detail calls).
// Closing it also reaps its stdio process. No shell, browser, roots or sampling.
func Open(ctx context.Context, cfg Config) (*Client, error) {
	if (cfg.URL == "") == (cfg.Command == "") {
		return nil, errors.New("MCP source requires exactly one URL or command")
	}
	var transport mcp.Transport
	if cfg.Command != "" {
		if cfg.Transport != "" && cfg.Transport != "stdio" {
			return nil, errors.New("MCP command requires stdio transport")
		}
		cmd := exec.CommandContext(ctx, cfg.Command, cfg.Args...)
		cmd.Env = []string{}
		// A local MCP needs runtime basics, not the gateway's OAuth secrets or
		// another provider's credentials. Additional inherited names are explicit.
		for _, key := range []string{"PATH", "HOME", "TMPDIR", "TMP", "TEMP", "LANG", "LC_ALL", "LC_CTYPE", "SSL_CERT_FILE", "SSL_CERT_DIR", "REQUESTS_CA_BUNDLE", "NODE_EXTRA_CA_CERTS", "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "all_proxy", "no_proxy"} {
			if value, ok := os.LookupEnv(key); ok {
				cmd.Env = append(cmd.Env, key+"="+value)
			}
		}
		for _, key := range cfg.EnvFrom {
			value, ok := os.LookupEnv(key)
			if !ok || value == "" || strings.ContainsAny(key, "=\x00") {
				return nil, errors.New("MCP source is missing a configured process environment variable")
			}
			cmd.Env = append(cmd.Env, key+"="+value)
		}
		for key, value := range cfg.Env {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
		// Provider stderr may contain credentials or result bodies. Do not pipe it
		// into the gateway audit log; errors expose only the failed operation.
		cmd.Stderr = io.Discard
		cmd.WaitDelay = 2 * time.Second
		transport = &mcp.CommandTransport{Command: cmd, TerminateDuration: time.Second, MaxLineLength: MaxResponseBytes}
	} else {
		if cfg.Transport != "" && cfg.Transport != "http" && cfg.Transport != "streamable-http" {
			return nil, errors.New("remote MCP requires streamable HTTP transport")
		}
		u, err := url.Parse(cfg.URL)
		if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil {
			return nil, errors.New("invalid MCP endpoint")
		}
		headers := make(http.Header)
		for key, value := range cfg.Headers {
			headers.Set(key, value)
		}
		for key, variable := range cfg.HeadersEnv {
			value, ok := os.LookupEnv(variable)
			if !ok || value == "" {
				return nil, errors.New("MCP source is missing a configured header environment variable")
			}
			headers.Set(key, value)
		}
		httpClient := &http.Client{
			Timeout:   cfg.Timeout(),
			Transport: &boundedTransport{base: http.DefaultTransport, origin: u.Scheme + "://" + u.Host, headers: headers},
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 5 || req.URL.Scheme != u.Scheme || req.URL.Host != u.Host || req.Method != via[0].Method {
					return errors.New("MCP endpoint redirect is not permitted")
				}
				return nil
			},
		}
		transport = &mcp.StreamableClientTransport{Endpoint: cfg.URL, HTTPClient: httpClient,
			DisableStandaloneSSE: true, MaxRetries: -1, MaxEventSize: MaxResponseBytes}
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "TravelMCP", Version: "2.0.0"}, &mcp.ClientOptions{
		Capabilities: &mcp.ClientCapabilities{}, MultiRoundTrip: &mcp.MultiRoundTripOptions{Disabled: true},
	})
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		return nil, safeError("initialize", ctx, err)
	}
	c := &Client{session: session, tools: map[string]*mcp.Tool{}}
	cursor := ""
	seen := map[string]bool{}
	for page := 0; page < 20; page++ {
		result, err := session.ListTools(ctx, &mcp.ListToolsParams{Cursor: cursor})
		if err != nil {
			c.Close()
			return nil, safeError("tools/list", ctx, err)
		}
		for _, tool := range result.Tools {
			c.tools[tool.Name] = tool
		}
		cursor = result.NextCursor
		if cursor == "" {
			return c, nil
		}
		if seen[cursor] {
			break
		}
		seen[cursor] = true
	}
	c.Close()
	return nil, errors.New("MCP tools/list pagination did not finish within its bound")
}

func (c *Client) Close() { _ = c.session.Close() }

func (c *Client) HasTool(name string) bool { return c.tools[name] != nil }

// Tools is intended for schema snapshot diagnostics, not arbitrary tool routing.
func (c *Client) Tools() map[string]*mcp.Tool { return c.tools }

type Result struct {
	Data json.RawMessage
	Text string
}

// Call preserves structured content and JSON text. It never treats isError or
// a prose-only payload as a successful empty search.
func (c *Client) Call(ctx context.Context, name string, arguments map[string]any) (Result, error) {
	if !c.HasTool(name) {
		return Result{}, fmt.Errorf("MCP source does not advertise required tool %s", name)
	}
	r, err := c.session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: arguments})
	if err != nil {
		return Result{}, safeError("tools/call "+name, ctx, err)
	}
	if r.IsError {
		return Result{}, safeToolError(name, r.Content)
	}
	if r.NeedsInput() {
		return Result{}, fmt.Errorf("MCP tool %s requires additional input", name)
	}
	var result Result
	if r.StructuredContent != nil {
		result.Data, err = json.Marshal(r.StructuredContent)
		if err != nil {
			return Result{}, errors.New("MCP structured result is not valid JSON")
		}
	}
	for _, block := range r.Content {
		if t, ok := block.(*mcp.TextContent); ok {
			if result.Text != "" {
				result.Text += "\n"
			}
			result.Text += t.Text
			if len(result.Data) == 0 && json.Valid([]byte(t.Text)) {
				result.Data = json.RawMessage(t.Text)
			}
		}
	}
	if len(result.Data) > MaxResponseBytes || len(result.Text) > MaxResponseBytes {
		return Result{}, errors.New("MCP result exceeds the response limit")
	}
	return result, nil
}

func safeToolError(name string, content []mcp.Content) error {
	// Inspect only for a few actionable classes. Never expose the provider's
	// body: it can contain query URLs, credentials or private response data.
	for _, block := range content {
		value, ok := block.(*mcp.TextContent)
		if !ok {
			continue
		}
		message := strings.ToLower(value.Text[:min(len(value.Text), 8192)])
		if status := httpErrorStatus(message); status != 0 {
			return fmt.Errorf("MCP tool %s failed (HTTP %d)", name, status)
		}
		switch {
		case strings.Contains(message, "rate limited by virail"):
			return fmt.Errorf("MCP tool %s failed: provider rate limit", name)
		case strings.Contains(message, "eai_again"), strings.Contains(message, "enotfound"), strings.Contains(message, "no such host"):
			return fmt.Errorf("MCP tool %s failed: DNS resolution failed", name)
		case strings.Contains(message, "not allowed by robots.txt"), strings.Contains(message, "disallowed by robots.txt"), strings.Contains(message, "robots.txt disallows"):
			return fmt.Errorf("MCP tool %s blocked by the source's robots policy", name)
		case strings.Contains(message, "timed out"), strings.Contains(message, "timeout"):
			return fmt.Errorf("MCP tool %s failed: provider timeout", name)
		}
	}
	return fmt.Errorf("MCP tool %s returned isError", name)
}

type boundedTransport struct {
	base    http.RoundTripper
	origin  string
	headers http.Header
}

func (t *boundedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme+"://"+req.URL.Host != t.origin {
		return nil, errors.New("cross-origin MCP request rejected")
	}
	copy := req.Clone(req.Context())
	for key, values := range t.headers {
		copy.Header[key] = append([]string(nil), values...)
	}
	r, err := t.base.RoundTrip(copy)
	if err != nil {
		return nil, err
	}
	r.Body = &boundedBody{ReadCloser: r.Body, remaining: MaxResponseBytes}
	return r, nil
}

type boundedBody struct {
	io.ReadCloser
	remaining int
}

func (b *boundedBody) Read(p []byte) (int, error) {
	if len(p) > b.remaining+1 {
		p = p[:b.remaining+1]
	}
	n, err := b.ReadCloser.Read(p)
	b.remaining -= n
	if b.remaining < 0 {
		return 0, errors.New("MCP response exceeds the response limit")
	}
	return n, err
}

var explicitHTTPStatus = regexp.MustCompile(`(?:^|\s)(?:http(?: status)?|status(?: code)?)[ :=]+([45][0-9]{2})\b`)

// The streamable SDK reports HTTP failures by status text alone. Accept
// explicit numeric status messages too, without matching digits in URLs or
// session IDs. Only a recognized status number may leave the bridge.
func httpErrorStatus(message string) int {
	message = strings.TrimSuffix(message, ": rejected by transport")
	if match := explicitHTTPStatus.FindStringSubmatch(message); match != nil {
		if code, err := strconv.Atoi(match[1]); err == nil && http.StatusText(code) != "" {
			return code
		}
	}
	for _, code := range []int{400, 401, 403, 404, 405, 406, 408, 409, 413, 422, 429, 500, 502, 503, 504} {
		status := strings.ToLower(http.StatusText(code))
		if message == status || strings.HasSuffix(message, ": "+status) || strings.HasSuffix(message, fmt.Sprintf("%d %s", code, status)) {
			return code
		}
	}
	return 0
}

// Do not expose URLs, response bodies, OAuth tokens or subprocess arguments in
// provider_statuses. Preserve only actionable error classes and cancellation.
func safeError(operation string, ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("MCP %s: %w", operation, ctx.Err())
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("MCP %s: %w", operation, context.DeadlineExceeded)
	}
	if errors.Is(err, mcp.ErrSessionMissing) {
		return fmt.Errorf("MCP %s failed: session no longer available", operation)
	}
	message := strings.ToLower(err.Error())
	if status := httpErrorStatus(message); status != 0 {
		return fmt.Errorf("MCP %s failed (HTTP %d)", operation, status)
	}
	switch {
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF), strings.HasSuffix(message, ": eof"):
		return fmt.Errorf("MCP %s failed: unexpected EOF", operation)
	case strings.Contains(message, "invalid params"), strings.Contains(message, "invalid arguments"):
		return fmt.Errorf("MCP %s failed: invalid arguments", operation)
	case strings.Contains(message, "no such host"):
		return fmt.Errorf("MCP %s failed: DNS resolution failed", operation)
	case strings.Contains(message, "connection reset"):
		return fmt.Errorf("MCP %s failed: connection reset", operation)
	}
	return fmt.Errorf("MCP %s failed; check source configuration and connectivity", operation)
}
