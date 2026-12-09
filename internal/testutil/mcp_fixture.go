package testutil

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ConfigureMCPSource serves real MCP initialize/list/call exchanges on loopback
// and configures exactly one independent source for an offline pipeline test.
func ConfigureMCPSource(t *testing.T, source string, handlers map[string]func(map[string]any) any) {
	t.Helper()
	server := mcp.NewServer(&mcp.Implementation{Name: source, Version: "fixture"}, nil)
	for name, handler := range handlers {
		server.AddTool(&mcp.Tool{Name: name, InputSchema: map[string]any{"type": "object"}}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			var args map[string]any
			if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
				return nil, err
			}
			return &mcp.CallToolResult{StructuredContent: handler(args), Content: []mcp.Content{}}, nil
		})
	}
	httpServer := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true}))
	t.Cleanup(httpServer.Close)
	data, err := json.Marshal(map[string]any{"mcpServers": map[string]any{source: map[string]any{"url": httpServer.URL}}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "mcp.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRVL_MCP_CONFIG", path)
}
