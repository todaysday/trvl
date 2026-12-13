package mcpbridge

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestMCPTransportDiagnostics(t *testing.T) {
	for _, code := range []int{400, 403, 429, 500, 502, 503, 504} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			server := bridgeServer(func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				return nil, errors.New("unexpected call")
			})
			h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
			var reject atomic.Bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if reject.Load() {
					http.Error(w, "provider detail private-sample", code)
					return
				}
				h.ServeHTTP(w, r)
			}))
			defer srv.Close()
			c, err := Open(t.Context(), Config{URL: srv.URL + "?query=private-sample-429"})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			reject.Store(true)
			_, err = c.Call(t.Context(), "search", map[string]any{})
			if want := fmt.Sprintf("MCP tools/call search failed (HTTP %d)", code); err == nil || err.Error() != want {
				t.Fatalf("got %v, expected %s", err, want)
			}
		})
	}
}

func TestMCPTransportDiagnosticsRedactDetails(t *testing.T) {
	for _, tt := range []struct{ message, want string }{
		{"Search failed: Virail search HTTP 503", "HTTP 503"},
		{"Search failed: Rate limited by Virail — wait a moment and try again.", "provider rate limit"},
		{"Unknown error https://private-sample/429", "returned isError"},
	} {
		err := safeToolError("search_transport", []mcp.Content{&mcp.TextContent{Text: tt.message + " private-sample"}})
		if !strings.Contains(err.Error(), tt.want) || strings.Contains(err.Error(), "private-sample") {
			t.Errorf("unexpected error %v", err)
		}
	}
	err := safeError("tools/call search_transport", t.Context(), errors.New("request https://private-sample/429?x=503: invalid params"))
	if !strings.Contains(err.Error(), "invalid arguments") || strings.Contains(err.Error(), "private-sample") {
		t.Fatalf("misread URL or leaked provider data: %v", err)
	}
}
