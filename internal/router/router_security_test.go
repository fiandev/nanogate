package router_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fiandev/nanogate/internal/config"
	"github.com/fiandev/nanogate/internal/mcp"
	"github.com/fiandev/nanogate/internal/observability"
	"github.com/fiandev/nanogate/internal/registry"
	"github.com/fiandev/nanogate/internal/router"
	"github.com/fiandev/nanogate/internal/security"
	"github.com/fiandev/nanogate/internal/transport/northbound"
)

type fakeInvoker struct {
	calls atomic.Int32
}

func (f *fakeInvoker) Call(_ context.Context, server string, req mcp.Request) (mcp.Response, error) {
	f.calls.Add(1)
	res, _ := mcp.NewResponse(req.ID, mcp.CallToolResult{
		Content: []mcp.Content{{Type: "text", Text: "ok:" + server}},
	})
	return *res, nil
}

func (f *fakeInvoker) CallStream(ctx context.Context, server string, req mcp.Request, emit func(json.RawMessage) error) error {
	return nil
}

func TestRouterSecurityWithStdioElicitation(t *testing.T) {
	reg := registry.New()
	reg.SetServer("fs", "", mcp.Capabilities{
		Tools: []mcp.Tool{{Name: "read_file", InputSchema: json.RawMessage(`{"type":"object"}`)}},
	})

	inv := &fakeInvoker{}
	rtr := router.New(reg, inv, observability.NewMetrics())

	enabled := true
	sec := security.NewEngine(&config.Config{
		Gateway: config.Gateway{
			Security: config.Security{
				Enabled:           &enabled,
				DefaultPermit:     config.PermitAllow,
				AskTimeoutSeconds: 5,
				Rules: []config.SecurityRule{
					{Path: "/etc/**", Permit: config.PermitDeny},
					{Path: "/var/log/**", Permit: config.PermitAsk},
					{Path: "/root/**", Permit: config.PermitAlwaysAsk},
				},
			},
		},
	})
	rtr.SetSecurity(sec)

	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()

	srv := northbound.NewStdioServer(c2sR, s2cW, rtr, observability.NewLogger("error"))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- srv.Run(ctx)
	}()

	enc := json.NewEncoder(c2sW)
	scanner := bufio.NewScanner(s2cR)

	readMsg := func() map[string]any {
		t.Helper()
		if !scanner.Scan() {
			t.Fatalf("unexpected EOF reading from server: %v", scanner.Err())
		}
		var m map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &m); err != nil {
			t.Fatalf("unmarshal server message: %v", err)
		}
		return m
	}

	// 1. Initialize WITH elicitation capability
	if err := enc.Encode(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": "2025-06-18",
			"capabilities":    map[string]any{"elicitation": map[string]any{}},
			"clientInfo":      map[string]any{"name": "test-client", "version": "1.0"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	initResp := readMsg()
	if initResp["error"] != nil {
		t.Fatalf("initialize error: %v", initResp["error"])
	}

	// 2. Call on /etc/passwd -> denied without elicitation
	if err := enc.Encode(map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/call",
		"params":  map[string]any{"name": "read_file", "arguments": map[string]any{"path": "/etc/passwd"}},
	}); err != nil {
		t.Fatal(err)
	}
	denyResp := readMsg()
	resMap := denyResp["result"].(map[string]any)
	if resMap["isError"] != true {
		t.Fatalf("expected isError=true for denied /etc/passwd, got %v", resMap)
	}

	// 3. Call on /var/log/syslog -> triggers elicitation/create (ask)
	if err := enc.Encode(map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params":  map[string]any{"name": "read_file", "arguments": map[string]any{"path": "/var/log/syslog"}},
	}); err != nil {
		t.Fatal(err)
	}
	elicitReq := readMsg()
	if elicitReq["method"] != "elicitation/create" {
		t.Fatalf("expected elicitation/create, got %v", elicitReq)
	}
	// Approve elicitation
	if err := enc.Encode(map[string]any{
		"jsonrpc": "2.0",
		"id":      elicitReq["id"],
		"result":  map[string]any{"action": "accept", "content": map[string]any{"confirm": true}},
	}); err != nil {
		t.Fatal(err)
	}
	askResp := readMsg()
	if askResp["result"].(map[string]any)["isError"] == true {
		t.Fatalf("expected approved ask call to succeed, got %v", askResp)
	}

	// 4. Second call on /var/log/syslog -> cached in session, NO elicitation!
	if err := enc.Encode(map[string]any{
		"jsonrpc": "2.0",
		"id":      4,
		"method":  "tools/call",
		"params":  map[string]any{"name": "read_file", "arguments": map[string]any{"path": "/var/log/syslog"}},
	}); err != nil {
		t.Fatal(err)
	}
	askResp2 := readMsg()
	if askResp2["id"] != float64(4) {
		t.Fatalf("expected direct response id=4 without elicitation, got %v", askResp2)
	}

	// 5. Call on /root/secret -> always-ask, decline it -> denied
	if err := enc.Encode(map[string]any{
		"jsonrpc": "2.0",
		"id":      5,
		"method":  "tools/call",
		"params":  map[string]any{"name": "read_file", "arguments": map[string]any{"path": "/root/secret"}},
	}); err != nil {
		t.Fatal(err)
	}
	elicitReq2 := readMsg()
	if elicitReq2["method"] != "elicitation/create" {
		t.Fatalf("expected elicitation/create for always-ask, got %v", elicitReq2)
	}
	if err := enc.Encode(map[string]any{
		"jsonrpc": "2.0",
		"id":      elicitReq2["id"],
		"result":  map[string]any{"action": "decline"},
	}); err != nil {
		t.Fatal(err)
	}
	alwaysResp := readMsg()
	if alwaysResp["result"].(map[string]any)["isError"] != true {
		t.Fatalf("expected declined always-ask to return isError=true, got %v", alwaysResp)
	}

	_ = c2sW.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("StdioServer.Run error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("StdioServer.Run did not exit")
	}
	if got := inv.calls.Load(); got != 2 {
		t.Fatalf("expected 2 downstream invocations (two /var/log/syslog calls), got %d", got)
	}
}
