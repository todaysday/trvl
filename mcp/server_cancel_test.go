package mcp

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Run a real stdio session with one occupied slot, queued requests and
// notifications arriving immediately after dispatch. The string ID "7" must
// remain independent from the number 7, and a cancelled call has no reply.
func TestServeStdio_CancelRunningAndQueued(t *testing.T) {
	t.Setenv("TRVL_MCP_TOOL_TIMEOUT", "5s")
	s := NewServer()
	s.toolSem = make(chan struct{}, 1)
	started := make(chan struct{})
	stopped := make(chan error, 1)
	s.handlers["slow"] = s.wrapHandler("slow", func(ctx context.Context, _ map[string]any, _ ElicitFunc, _ SamplingFunc, _ ProgressFunc) ([]ContentBlock, any, error) {
		close(started)
		<-ctx.Done()
		stopped <- ctx.Err()
		return nil, nil, ctx.Err()
	})
	s.handlers["queued"] = s.wrapHandler("queued", func(ctx context.Context, _ map[string]any, _ ElicitFunc, _ SamplingFunc, _ ProgressFunc) ([]ContentBlock, any, error) {
		t.Error("cancelled queued call started")
		return nil, nil, nil
	})
	s.handlers["other"] = s.wrapHandler("other", func(ctx context.Context, _ map[string]any, _ ElicitFunc, _ SamplingFunc, _ ProgressFunc) ([]ContentBlock, any, error) {
		return []ContentBlock{{Type: "text", Text: "ok"}}, nil, nil
	})
	reader, writer := io.Pipe()
	defer writer.Close()
	var out bytes.Buffer
	done := make(chan error, 1)
	go func() { done <- s.ServeStdio(reader, &out) }()
	_, err := io.WriteString(writer, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"slow"}}`+"\n")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("handler not started")
	}
	_, err = io.WriteString(writer, `{"jsonrpc":"2.0","id":"7","method":"tools/call","params":{"name":"other"}}
{"jsonrpc":"2.0","id":9007199254740992,"method":"tools/call","params":{"name":"other"}}
{"jsonrpc":"2.0","id":9007199254740993,"method":"tools/call","params":{"name":"queued"}}
{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":9007199254740993}}
{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":7}}
{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":7}}
{"jsonrpc":"2.0","id":9,"method":"ping"}
`)
	if err != nil {
		t.Fatal(err)
	}
	_ = writer.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancellation did not release the slot")
	}
	if !errors.Is(<-stopped, context.Canceled) || len(s.toolSem) != 0 {
		t.Fatal("running tool not cancelled cleanly")
	}
	got := map[string]int{}
	for _, line := range bytes.Split(bytes.TrimSpace(out.Bytes()), []byte("\n")) {
		var resp Response
		if err := decodeStdioFrame(line, &resp); err != nil {
			t.Fatal(err)
		}
		if resp.ID != nil {
			got[idKey(resp.ID)]++
		}
		if resp.Error != nil {
			t.Fatalf("unexpected response: %s", line)
		}
	}
	if len(got) != 3 || got["9007199254740992"] != 1 || got[`"7"`] != 1 || got["9"] != 1 {
		t.Fatalf("wrong replies: %s", out.String())
	}
}

func TestHTTPHandler_CancelRunningTool(t *testing.T) {
	h := NewHTTPServer(0)
	started := make(chan struct{})
	h.server.handlers["slow"] = func(ctx context.Context, _ map[string]any, _ ElicitFunc, _ SamplingFunc, _ ProgressFunc) ([]ContentBlock, any, error) {
		close(started)
		<-ctx.Done()
		return nil, nil, ctx.Err()
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, "POST", "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"slow"}}`))
	done := make(chan struct{})
	go func() { h.handleMCP(httptest.NewRecorder(), req); close(done) }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("handler not started")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("client disconnect did not stop the tool")
	}
}

func TestToolCancelDuringElicitation(t *testing.T) {
	s := NewServer()
	s.clientCapabilities.Elicitation = &ElicitationCapability{}
	r, w := io.Pipe()
	defer r.Close()
	defer w.Close()
	s.notifyWriter = w
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	elicit := s.makeElicitFuncContext(ctx)
	done := make(chan error, 1)
	go func() { _, err := elicit("test", nil); done <- err }()
	// Read until a full elicitation request has been written, leaving the
	// other end open to exercise cancellation while awaiting the answer.
	read := make(chan error, 1)
	go func() { _, err := bufio.NewReader(r).ReadString('\n'); read <- err }()
	select {
	case err := <-read:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("elicitation not sent")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || len(s.pendingElicit) != 0 {
			t.Fatal("elicitation not cleaned up")
		}
	case <-time.After(time.Second):
		t.Fatal("tool remained blocked pending elicitation")
	}
}
