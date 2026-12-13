package test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/fiandev/nanogate/internal/config"
	"github.com/fiandev/nanogate/internal/mcp"
	"github.com/fiandev/nanogate/internal/observability"
)

type poolBackendStub struct {
	name   string
	server *httptest.Server
	calls  atomic.Int64
	down   atomic.Bool
}

func newPoolBackendStub(t *testing.T, name string) *poolBackendStub {
	t.Helper()
	b := &poolBackendStub{name: name}
	b.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if b.down.Load() {
			http.Error(w, "backend down", http.StatusServiceUnavailable)
			return
		}
		var req mcp.Request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if mcp.IsNotification(&req) {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		reply := func(result any) {
			resp, err := mcp.NewResponse(req.ID, result)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			writeSlowResponse(w, resp)
		}
		switch req.Method {
		case "initialize":
			reply(mcp.InitializeResult{
				ProtocolVersion: mcp.JSONRPCVersion,
				Capabilities:    mcp.ServerCapabilities{Tools: &mcp.ToolsCapability{}},
				ServerInfo:      mcp.Implementation{Name: name, Version: "1.0.0"},
			})
		case "tools/list":
			reply(mcp.ListToolsResult{
				Tools: []mcp.Tool{{Name: "ping_backend", Description: "returns backend name", InputSchema: json.RawMessage(`{"type":"object"}`)}},
			})
		case "resources/list":
			reply(mcp.ListResourcesResult{})
		case "prompts/list":
			reply(mcp.ListPromptsResult{})
		case "tools/call":
			b.calls.Add(1)
			reply(map[string]any{
				"content": []map[string]any{{"type": "text", "text": b.name}},
			})
		default:
			reply(map[string]any{})
		}
	}))
	t.Cleanup(b.server.Close)
	return b
}

func TestPoolE2ERoundRobinFailoverAndHotReload(t *testing.T) {
	bA := newPoolBackendStub(t, "inst-a")
	bB := newPoolBackendStub(t, "inst-b")
	bC := newPoolBackendStub(t, "inst-c")

	addr := freeAddr(t)
	poolSrv := config.Server{
		Name:     "calc",
		Protocol: "http",
		Strategy: config.StrategyRoundRobin,
		HealthCheck: config.HealthCheck{
			FailureThreshold: 1,
			CooldownSeconds:  60,
		},
		Instances: []config.Instance{
			{Name: "a", URL: bA.server.URL},
			{Name: "b", URL: bB.server.URL},
		},
	}

	h := startReloadGateway(t, reloadHTTPConfig(addr, poolSrv))
	session := h.openSession(t)

	// Registry exposes a single capability set regardless of pool size.
	tools := session.listTools(t)
	if len(tools) != 1 || !tools["ping_backend"] {
		t.Fatalf("tools = %v, want only ping_backend", tools)
	}

	// 4 calls should round-robin evenly: 2 to inst-a, 2 to inst-b.
	for i := 0; i < 4; i++ {
		_ = session.callTool(t, "ping_backend", `{}`)
	}
	if bA.calls.Load() != 2 || bB.calls.Load() != 2 {
		t.Fatalf("round-robin counts = (%d, %d), want (2, 2)", bA.calls.Load(), bB.calls.Load())
	}

	// Simulate inst-a failure: next call hits inst-a and ejects it; following
	// calls route exclusively to healthy inst-b.
	bA.down.Store(true)
	resp, err := session.call(mcp.Request{
		JSONRPC: mcp.JSONRPCVersion,
		ID:      json.RawMessage(`"fail-1"`),
		Method:  "tools/call",
		Params:  json.RawMessage(`{"name":"ping_backend","arguments":{}}`),
	})
	if err == nil && resp.Error == nil {
		t.Fatal("expected error from downed inst-a")
	}

	bCallsBefore := bB.calls.Load()
	for i := 0; i < 3; i++ {
		got := session.callTool(t, "ping_backend", `{}`)
		if got != "inst-b" {
			t.Fatalf("call %d routed to %q, want inst-b", i, got)
		}
	}
	if bB.calls.Load() != bCallsBefore+3 {
		t.Fatalf("inst-b calls = %d, want %d", bB.calls.Load(), bCallsBefore+3)
	}

	// Runtime pool membership mutation via hot-reload: add inst-c and remove inst-a.
	updatedSrv := poolSrv
	updatedSrv.Instances = []config.Instance{
		{Name: "b", URL: bB.server.URL},
		{Name: "c", URL: bC.server.URL},
	}
	h.writeConfig(t, h.configWith(updatedSrv))
	waitForStats(t, h.gw, "pool reload", func(st observability.ReloadStats) bool {
		return st.Updated == 1 && st.Failures == 0
	})
	session.assertAlive(t)

	bCallsBefore = bB.calls.Load()
	cCallsBefore := bC.calls.Load()
	for i := 0; i < 4; i++ {
		_ = session.callTool(t, "ping_backend", `{}`)
	}
	if bB.calls.Load() != bCallsBefore+2 || bC.calls.Load() != cCallsBefore+2 {
		t.Fatalf("post-reload pool counts = (b:+%d, c:+%d), want (+2, +2)",
			bB.calls.Load()-bCallsBefore, bC.calls.Load()-cCallsBefore)
	}
}
