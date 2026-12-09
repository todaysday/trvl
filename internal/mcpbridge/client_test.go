package mcpbridge

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func bridgeServer(handler mcp.ToolHandler) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "fixture", Version: "1"}, nil)
	s.AddTool(&mcp.Tool{Name: "search", InputSchema: map[string]any{"type": "object"}}, handler)
	return s
}

func TestHTTPJSONAndSSESessions(t *testing.T) {
	for _, stateless := range []bool{true, false} {
		for _, asJSON := range []bool{true, false} {
			t.Run(strings.Join([]string{map[bool]string{true: "stateless", false: "stateful"}[stateless], map[bool]string{true: "json", false: "sse"}[asJSON]}, "-"), func(t *testing.T) {
				var calls atomic.Int32
				s := bridgeServer(func(ctx context.Context, r *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
					calls.Add(1)
					return &mcp.CallToolResult{StructuredContent: map[string]any{"count": 1}, Content: []mcp.Content{}}, nil
				})
				h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, &mcp.StreamableHTTPOptions{Stateless: stateless, JSONResponse: asJSON})
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Header.Get("X-Provider-Key") != "test-provider-only" {
						t.Error("configured header missing")
					}
					if r.Method == http.MethodGet {
						t.Error("standalone SSE must be disabled")
					}
					h.ServeHTTP(w, r)
				}))
				defer server.Close()
				t.Setenv("FIXTURE_PROVIDER_KEY", "test-provider-only")
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				c, err := Open(ctx, Config{URL: server.URL, HeadersEnv: map[string]string{"X-Provider-Key": "FIXTURE_PROVIDER_KEY"}})
				if err != nil {
					t.Fatal(err)
				}
				defer c.Close()
				for i := 0; i < 2; i++ {
					r, err := c.Call(ctx, "search", map[string]any{})
					if err != nil || !strings.Contains(string(r.Data), `"count":1`) {
						t.Fatalf("bad result: %s %v", r.Data, err)
					}
				}
				if calls.Load() != 2 {
					t.Fatalf("replayed query: %d", calls.Load())
				}
				if _, err := c.Call(ctx, "unadvertised", nil); err == nil {
					t.Fatal("unadvertised tool accepted")
				}
			})
		}
	}
}

func TestToolErrorAndDeadline(t *testing.T) {
	for _, slow := range []bool{false, true} {
		t.Run(map[bool]string{false: "isError", true: "deadline"}[slow], func(t *testing.T) {
			s := bridgeServer(func(ctx context.Context, r *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				if slow {
					// Stateless servers need not receive the client's cancellation
					// notification. Bound the fixture itself so server cleanup cannot hang.
					select {
					case <-ctx.Done():
						return nil, ctx.Err()
					case <-time.After(200 * time.Millisecond):
						return &mcp.CallToolResult{Content: []mcp.Content{}}, nil
					}
				}
				return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "secret-provider-token"}}}, nil
			})
			h := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true}))
			defer h.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			c, err := Open(ctx, Config{URL: h.URL})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			callCtx, done := context.WithTimeout(ctx, 30*time.Millisecond)
			defer done()
			_, err = c.Call(callCtx, "search", nil)
			if err == nil {
				t.Fatal("failure interpreted as success")
			}
			if strings.Contains(err.Error(), "secret-provider-token") {
				t.Fatal("provider body leaked")
			}
			if slow && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("deadline lost: %v", err)
			}
		})
	}
}

func TestStdioHelper(t *testing.T) {
	if os.Getenv("TRVL_MCP_STDIO_FIXTURE") != "1" {
		return
	}
	s := bridgeServer(func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		payload, _ := json.Marshal(map[string]any{"from": "stdio", "gatewaySecretPresent": os.Getenv("GATEWAY_SECRET_FIXTURE") != "", "selectedProviderKey": os.Getenv("SELECTED_PROVIDER_FIXTURE")})
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(payload)}}}, nil
	})
	if err := s.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		os.Exit(2)
	}
	os.Exit(0)
}

func TestStdioLifecycleAndJSONText(t *testing.T) {
	t.Setenv("GATEWAY_SECRET_FIXTURE", "must-not-leak")
	t.Setenv("SELECTED_PROVIDER_FIXTURE", "explicit-provider-only")
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	c, err := Open(ctx, Config{Command: os.Args[0], Args: []string{"-test.run=^TestStdioHelper$"}, Env: map[string]string{"TRVL_MCP_STDIO_FIXTURE": "1"}, EnvFrom: []string{"SELECTED_PROVIDER_FIXTURE"}})
	if err != nil {
		t.Fatal(err)
	}
	r, err := c.Call(ctx, "search", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	var p map[string]any
	if err := json.Unmarshal(r.Data, &p); err != nil || p["from"] != "stdio" {
		t.Fatalf("bad stdio payload %s", r.Data)
	}
	if p["gatewaySecretPresent"] != false || p["selectedProviderKey"] != "explicit-provider-only" {
		t.Fatal("stdio environment was not scoped to its configured provider")
	}
	c.Close()
}

func TestRedirectDoesNotForwardCredentials(t *testing.T) {
	var reached atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached.Store(true) }))
	defer target.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer source.Close()
	_, err := Open(context.Background(), Config{URL: source.URL, Headers: map[string]string{"Authorization": "Bearer secret"}})
	if err == nil || reached.Load() {
		t.Fatal("cross-origin redirect leaked a request")
	}
	if strings.Contains(err.Error(), "secret") {
		t.Fatal("credentials leaked")
	}
}

func TestToolFailureClassIsUsefulWithoutLeakingProviderBody(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{"getaddrinfo EAI_AGAIN https://private.example?token=secret", "DNS resolution failed"},
		{"robots.txt disallows https://private.example?token=secret", "robots policy"},
		{"provider timeout https://private.example?token=secret", "provider timeout"},
		{"unexpected response containing secret", "returned isError"},
	} {
		err := safeToolError("search", []mcp.Content{&mcp.TextContent{Text: tc.body}})
		if !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "private.example") {
			t.Fatalf("incorrect classification or leaked provider data: %v", err)
		}
	}
}
