package test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fiandev/nanogate/internal/child"
	"github.com/fiandev/nanogate/internal/config"
	"github.com/fiandev/nanogate/internal/gateway"
	"github.com/fiandev/nanogate/internal/mcp"
)

// TestHelperMCPServer acts as a fake stdio MCP child process when invoked with
// NANOGATE_TEST_HELPER=1. Args after "--": <serverName> <markerFile> <crashOnceFile>.
func TestHelperMCPServer(t *testing.T) {
	if os.Getenv("NANOGATE_TEST_HELPER") != "1" {
		return
	}

	args := flag.Args()
	if len(args) < 3 {
		fmt.Fprintln(os.Stderr, "helper requires 3 args: serverName markerFile crashOnceFile")
		os.Exit(2)
	}
	serverName, markerFile, crashOnceFile := args[0], args[1], args[2]

	// Record each spawn as a line in markerFile.
	if markerFile != "" && markerFile != "-" {
		f, err := os.OpenFile(markerFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err == nil {
			_, _ = fmt.Fprintf(f, "spawn %d\n", os.Getpid())
			_ = f.Close()
		}
	}

	br := bufio.NewReader(os.Stdin)
	bw := bufio.NewWriter(os.Stdout)

	writeResp := func(resp mcp.Response) {
		b, _ := json.Marshal(resp)
		_, _ = bw.Write(b)
		_ = bw.WriteByte('\n')
		_ = bw.Flush()
	}

	for {
		line, err := br.ReadBytes('\n')
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			var req mcp.Request
			if uErr := json.Unmarshal(trimmed, &req); uErr != nil {
				writeResp(*mcp.NewErrorResponse(nil, mcp.NewParseError(uErr.Error())))
			} else if !mcp.IsNotification(&req) {
				switch req.Method {
				case "initialize":
					resp, _ := mcp.NewResponse(req.ID, mcp.InitializeResult{
						ProtocolVersion: "2024-11-05",
						Capabilities: mcp.ServerCapabilities{
							Tools: &mcp.ToolsCapability{},
						},
						ServerInfo: mcp.Implementation{Name: serverName, Version: "0.1.0"},
					})
					writeResp(*resp)
				case "tools/list":
					resp, _ := mcp.NewResponse(req.ID, mcp.ListToolsResult{
						Tools: []mcp.Tool{
							{
								Name:        "echo",
								Description: "echo from " + serverName,
								InputSchema: json.RawMessage(`{"type":"object"}`),
							},
						},
					})
					writeResp(*resp)
				case "resources/list":
					resp, _ := mcp.NewResponse(req.ID, mcp.ListResourcesResult{})
					writeResp(*resp)
				case "prompts/list":
					resp, _ := mcp.NewResponse(req.ID, mcp.ListPromptsResult{})
					writeResp(*resp)
				case "tools/call":
					if crashOnceFile != "" && crashOnceFile != "-" {
						if _, statErr := os.Stat(crashOnceFile); statErr == nil {
							_ = os.Remove(crashOnceFile)
							os.Exit(1)
						}
					}
					var p mcp.CallToolParams
					_ = json.Unmarshal(req.Params, &p)
					resp, _ := mcp.NewResponse(req.ID, mcp.CallToolResult{
						Content: []mcp.Content{
							{
								Type: "text",
								Text: serverName + ":" + p.Name + ":" + string(p.Arguments),
							},
						},
					})
					writeResp(*resp)
				default:
					writeResp(*mcp.NewErrorResponse(req.ID, mcp.NewMethodNotFound(req.Method)))
				}
			}
		}
		if err != nil {
			break
		}
	}
	os.Exit(0)
}

func testLogger() *slog.Logger {
	return slog.New(slog.NewJSONHandler(io.Discard, nil))
}

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func helperStdioServer(name, markerFile, crashOnceFile string) config.Server {
	if markerFile == "" {
		markerFile = "-"
	}
	if crashOnceFile == "" {
		crashOnceFile = "-"
	}
	lazy := true
	return config.Server{
		Name:     name,
		Protocol: "stdio",
		Command:  "env",
		Args:     []string{"NANOGATE_TEST_HELPER=1", os.Args[0], "-test.run=^TestHelperMCPServer$", "--", name, markerFile, crashOnceFile},
		LazyLoad: &lazy,
	}
}

func spawnCount(t *testing.T, markerFile string) int {
	t.Helper()
	b, err := os.ReadFile(markerFile)
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	if err != nil {
		t.Fatalf("read marker %s: %v", markerFile, err)
	}
	trimmed := strings.TrimSpace(string(b))
	if trimmed == "" {
		return 0
	}
	return len(strings.Split(trimmed, "\n"))
}

func startHTTPGateway(t *testing.T, cfg *config.Config) (baseURL string, gw *gateway.Gateway, cancel context.CancelFunc) {
	t.Helper()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("validate config: %v", err)
	}

	gw, err := gateway.New(cfg, testLogger())
	if err != nil {
		t.Fatalf("gateway.New: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		errCh <- gw.Run(ctx)
	}()

	t.Cleanup(func() {
		cancel()
		if runErr := <-errCh; runErr != nil {
			t.Errorf("gateway.Run exited with error: %v", runErr)
		}
	})

	baseURL = "http://" + cfg.Gateway.Listen
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get(baseURL + "/healthz")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return baseURL, gw, cancel
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("gateway %s did not become ready", baseURL)
	return "", nil, nil
}

func postMCP(t *testing.T, url, token string, req mcp.Request) (int, mcp.Response) {
	t.Helper()
	body, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal req: %v", err)
	}
	httpReq, err := http.NewRequest(http.MethodPost, url+"/mcp", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if token != "" {
		httpReq.Header.Set("Authorization", "Bearer "+token)
	}

	httpResp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		t.Fatalf("do request: %v", err)
	}
	defer httpResp.Body.Close()

	var rpcResp mcp.Response
	_ = json.NewDecoder(httpResp.Body).Decode(&rpcResp)
	return httpResp.StatusCode, rpcResp
}

func newFakeHTTPMCPServer(t *testing.T, serverName string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req mcp.Request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if mcp.IsNotification(&req) {
			w.WriteHeader(http.StatusAccepted)
			return
		}

		var resp *mcp.Response
		switch req.Method {
		case "initialize":
			resp, _ = mcp.NewResponse(req.ID, mcp.InitializeResult{
				ProtocolVersion: "2024-11-05",
				Capabilities:    mcp.ServerCapabilities{Tools: &mcp.ToolsCapability{}},
				ServerInfo:      mcp.Implementation{Name: serverName, Version: "0.1.0"},
			})
		case "tools/list":
			resp, _ = mcp.NewResponse(req.ID, mcp.ListToolsResult{
				Tools: []mcp.Tool{
					{
						Name:        "echo",
						Description: "http echo from " + serverName,
						InputSchema: json.RawMessage(`{"type":"object"}`),
					},
				},
			})
		case "resources/list":
			resp, _ = mcp.NewResponse(req.ID, mcp.ListResourcesResult{})
		case "prompts/list":
			resp, _ = mcp.NewResponse(req.ID, mcp.ListPromptsResult{})
		case "tools/call":
			var p mcp.CallToolParams
			_ = json.Unmarshal(req.Params, &p)
			resp, _ = mcp.NewResponse(req.ID, mcp.CallToolResult{
				Content: []mcp.Content{{Type: "text", Text: serverName + ":" + p.Name}},
			})
		default:
			resp = mcp.NewErrorResponse(req.ID, mcp.NewMethodNotFound(req.Method))
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
}

func waitForState(t *testing.T, mgr *child.Manager, server string, want child.State, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if st, ok := mgr.State(server); ok && st == want {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	st, _ := mgr.State(server)
	t.Fatalf("server %s state = %q, want %q", server, st, want)
}

func TestE2ELazySpawnAndIdlePruning(t *testing.T) {
	t.Setenv("NANOGATE_TEST_HELPER", "1")
	dir := t.TempDir()
	marker := filepath.Join(dir, "alpha.spawns")

	cfg := &config.Config{
		Gateway: config.Gateway{
			NorthboundProtocol: "http",
			Listen:             freeAddr(t),
			AuthToken:          "tok",
			Optimization:       config.Optimization{IdleTimeoutSeconds: 1},
		},
		MCPServers: []config.Server{
			helperStdioServer("alpha", marker, ""),
		},
	}

	baseURL, gw, _ := startHTTPGateway(t, cfg)

	// Probe ran once during startup and stopped the lazy child immediately.
	if got := spawnCount(t, marker); got != 1 {
		t.Fatalf("after startup probe: spawnCount = %d, want 1", got)
	}
	waitForState(t, gw.Manager(), "alpha", child.StateStopped, time.Second)

	// tools/list must be served from cache without spawning.
	status, listResp := postMCP(t, baseURL, "tok", mcp.Request{
		JSONRPC: mcp.JSONRPCVersion,
		ID:      json.RawMessage("1"),
		Method:  "tools/list",
	})
	if status != http.StatusOK || listResp.Error != nil {
		t.Fatalf("tools/list failed: status=%d err=%v", status, listResp.Error)
	}
	if got := spawnCount(t, marker); got != 1 {
		t.Fatalf("tools/list spawned child unexpectedly: spawnCount = %d, want 1", got)
	}

	// First tools/call lazily spawns the child.
	status, callResp := postMCP(t, baseURL, "tok", mcp.Request{
		JSONRPC: mcp.JSONRPCVersion,
		ID:      json.RawMessage("2"),
		Method:  "tools/call",
		Params:  json.RawMessage(`{"name":"echo","arguments":{"msg":"hi"}}`),
	})
	if status != http.StatusOK || callResp.Error != nil {
		t.Fatalf("tools/call failed: status=%d err=%v", status, callResp.Error)
	}
	if got := spawnCount(t, marker); got != 2 {
		t.Fatalf("after first tools/call: spawnCount = %d, want 2", got)
	}
	var res mcp.CallToolResult
	if err := json.Unmarshal(callResp.Result, &res); err != nil {
		t.Fatalf("unmarshal CallToolResult: %v (raw=%s)", err, callResp.Result)
	}
	if len(res.Content) != 1 || !strings.HasPrefix(res.Content[0].Text, "alpha:echo:") {
		t.Fatalf("unexpected tool result: %+v", res)
	}

	// Wait for idle timeout reaper (1s idle + 500ms interval) to stop child.
	waitForState(t, gw.Manager(), "alpha", child.StateStopped, 4*time.Second)

	// Subsequent call respawns child automatically.
	status, callResp2 := postMCP(t, baseURL, "tok", mcp.Request{
		JSONRPC: mcp.JSONRPCVersion,
		ID:      json.RawMessage("3"),
		Method:  "tools/call",
		Params:  json.RawMessage(`{"name":"echo","arguments":{"msg":"again"}}`),
	})
	if status != http.StatusOK || callResp2.Error != nil {
		t.Fatalf("respawn tools/call failed: status=%d err=%v", status, callResp2.Error)
	}
	if got := spawnCount(t, marker); got != 3 {
		t.Fatalf("after respawn tools/call: spawnCount = %d, want 3", got)
	}
}

func TestE2ECrashIsolationAndRespawn(t *testing.T) {
	t.Setenv("NANOGATE_TEST_HELPER", "1")
	dir := t.TempDir()
	marker := filepath.Join(dir, "crashy.spawns")
	crashFlag := filepath.Join(dir, "crash.once")

	cfg := &config.Config{
		Gateway: config.Gateway{
			NorthboundProtocol: "http",
			Listen:             freeAddr(t),
			AuthToken:          "tok",
		},
		MCPServers: []config.Server{
			helperStdioServer("crashy", marker, crashFlag),
		},
	}

	baseURL, _, _ := startHTTPGateway(t, cfg)

	// Arm crash-once after startup probe completes.
	if err := os.WriteFile(crashFlag, []byte("1"), 0o600); err != nil {
		t.Fatalf("write crash flag: %v", err)
	}

	// First call triggers child crash; gateway stays alive and returns JSON-RPC error.
	status, resp1 := postMCP(t, baseURL, "tok", mcp.Request{
		JSONRPC: mcp.JSONRPCVersion,
		ID:      json.RawMessage("1"),
		Method:  "tools/call",
		Params:  json.RawMessage(`{"name":"echo"}`),
	})
	if status != http.StatusOK || resp1.Error == nil {
		t.Fatalf("expected JSON-RPC error on crashed child, got status=%d resp=%+v", status, resp1)
	}

	// Next call respawns child and succeeds.
	status, resp2 := postMCP(t, baseURL, "tok", mcp.Request{
		JSONRPC: mcp.JSONRPCVersion,
		ID:      json.RawMessage("2"),
		Method:  "tools/call",
		Params:  json.RawMessage(`{"name":"echo"}`),
	})
	if status != http.StatusOK || resp2.Error != nil {
		t.Fatalf("expected recovery on next call, got status=%d err=%v", status, resp2.Error)
	}
	var res mcp.CallToolResult
	if err := json.Unmarshal(resp2.Result, &res); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}
	if len(res.Content) != 1 || !strings.HasPrefix(res.Content[0].Text, "crashy:echo:") {
		t.Fatalf("unexpected result after respawn: %+v", res)
	}
}

func TestE2EHTTPAuthCollisionNamespacingAndConcurrency(t *testing.T) {
	t.Setenv("NANOGATE_TEST_HELPER", "1")
	dir := t.TempDir()
	marker := filepath.Join(dir, "stdio.spawns")

	httpChild := newFakeHTTPMCPServer(t, "httpchild")
	defer httpChild.Close()

	cfg := &config.Config{
		Gateway: config.Gateway{
			NorthboundProtocol: "http",
			Listen:             freeAddr(t),
			AuthToken:          "super-secret",
		},
		MCPServers: []config.Server{
			helperStdioServer("stdiochild", marker, ""),
			{
				Name:     "httpchild",
				Protocol: "http",
				URL:      httpChild.URL,
			},
		},
	}

	baseURL, _, _ := startHTTPGateway(t, cfg)

	// 1. Auth checks: missing and invalid Bearer tokens return 401.
	stMissing, _ := postMCP(t, baseURL, "", mcp.Request{
		JSONRPC: mcp.JSONRPCVersion,
		ID:      json.RawMessage("1"),
		Method:  "tools/list",
	})
	if stMissing != http.StatusUnauthorized {
		t.Fatalf("missing token status = %d, want 401", stMissing)
	}
	stBad, _ := postMCP(t, baseURL, "wrong-token", mcp.Request{
		JSONRPC: mcp.JSONRPCVersion,
		ID:      json.RawMessage("1"),
		Method:  "tools/list",
	})
	if stBad != http.StatusUnauthorized {
		t.Fatalf("bad token status = %d, want 401", stBad)
	}

	// 2. Collision auto-namespacing: both children expose "echo", so registry exposes
	// "stdiochild_echo" and "httpchild_echo".
	status, listResp := postMCP(t, baseURL, "super-secret", mcp.Request{
		JSONRPC: mcp.JSONRPCVersion,
		ID:      json.RawMessage("2"),
		Method:  "tools/list",
	})
	if status != http.StatusOK || listResp.Error != nil {
		t.Fatalf("tools/list failed: status=%d err=%v", status, listResp.Error)
	}
	var listRes mcp.ListToolsResult
	if err := json.Unmarshal(listResp.Result, &listRes); err != nil {
		t.Fatalf("unmarshal tools/list: %v", err)
	}
	gotNames := map[string]bool{}
	for _, tool := range listRes.Tools {
		gotNames[tool.Name] = true
	}
	if !gotNames["stdiochild_echo"] || !gotNames["httpchild_echo"] {
		t.Fatalf("expected auto-namespaced tools stdiochild_echo and httpchild_echo, got %v", gotNames)
	}

	// 3. Namespace stripping on tools/call + 60 concurrent calls across stdio & HTTP children.
	const total = 60
	var wg sync.WaitGroup
	errs := make(chan error, total)

	for i := range total {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			targetTool := "stdiochild_echo"
			wantPrefix := "stdiochild:echo"
			if idx%2 == 1 {
				targetTool = "httpchild_echo"
				wantPrefix = "httpchild:echo"
			}
			st, resp := postMCP(t, baseURL, "super-secret", mcp.Request{
				JSONRPC: mcp.JSONRPCVersion,
				ID:      json.RawMessage(fmt.Sprintf("%d", idx+10)),
				Method:  "tools/call",
				Params:  json.RawMessage(fmt.Sprintf(`{"name":%q}`, targetTool)),
			})
			if st != http.StatusOK {
				errs <- fmt.Errorf("call %d status=%d", idx, st)
				return
			}
			if resp.Error != nil {
				errs <- fmt.Errorf("call %d rpc error=%v", idx, resp.Error)
				return
			}
			var res mcp.CallToolResult
			if err := json.Unmarshal(resp.Result, &res); err != nil {
				errs <- fmt.Errorf("call %d unmarshal: %w", idx, err)
				return
			}
			if len(res.Content) != 1 || !strings.HasPrefix(res.Content[0].Text, wantPrefix) {
				errs <- fmt.Errorf("call %d got %+v, want prefix %q", idx, res, wantPrefix)
			}
		}(i)
	}
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Fatal(err)
	}
}

func TestE2EStdioNorthbound(t *testing.T) {
	t.Setenv("NANOGATE_TEST_HELPER", "1")
	dir := t.TempDir()
	marker := filepath.Join(dir, "stdio.spawns")

	cfg := &config.Config{
		Gateway: config.Gateway{
			NorthboundProtocol: "stdio",
		},
		MCPServers: []config.Server{
			helperStdioServer("alpha", marker, ""),
		},
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()

	gw, err := gateway.NewWithStdio(cfg, testLogger(), inR, outW)
	if err != nil {
		t.Fatalf("gateway.NewWithStdio: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	runDone := make(chan error, 1)
	go func() {
		runDone <- gw.Run(ctx)
	}()

	// Write initialize, tools/list, tools/call over stdin pipe.
	go func() {
		reqs := []string{
			`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","clientInfo":{"name":"test","version":"1"}}}`,
			`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
			`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"echo","arguments":{"k":"v"}}}`,
		}
		for _, r := range reqs {
			_, _ = io.WriteString(inW, r+"\n")
		}
		_ = inW.Close()
	}()

	br := bufio.NewReader(outR)
	resps := make(map[string]mcp.Response)
	for len(resps) < 3 {
		line, err := br.ReadBytes('\n')
		if err != nil {
			t.Fatalf("read stdout line: %v", err)
		}
		var resp mcp.Response
		if err := json.Unmarshal(bytes.TrimSpace(line), &resp); err != nil {
			t.Fatalf("unmarshal stdout response %q: %v", line, err)
		}
		resps[string(resp.ID)] = resp
	}

	cancel()
	if err := <-runDone; err != nil {
		t.Fatalf("gateway.Run: %v", err)
	}

	if resps["3"].Error != nil {
		t.Fatalf("tools/call error: %v", resps["3"].Error)
	}
	var callRes mcp.CallToolResult
	if err := json.Unmarshal(resps["3"].Result, &callRes); err != nil {
		t.Fatalf("unmarshal CallToolResult: %v (raw=%s)", err, resps["3"].Result)
	}
	if len(callRes.Content) != 1 || !strings.HasPrefix(callRes.Content[0].Text, "alpha:echo:") {
		t.Fatalf("unexpected stdio tools/call result: %+v", callRes)
	}
}
