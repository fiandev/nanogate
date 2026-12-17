package router

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/fiandev/nanogate/internal/mcp"
	"github.com/fiandev/nanogate/internal/observability"
	"github.com/fiandev/nanogate/internal/registry"
)

type recordedCall struct {
	server string
	req    mcp.Request
	stream bool
}

type fakeInvoker struct {
	mu       sync.Mutex
	calls    []recordedCall
	callFn   func(ctx context.Context, server string, req mcp.Request) (mcp.Response, error)
	streamFn func(ctx context.Context, server string, req mcp.Request, emit func(json.RawMessage) error) error
}

func (f *fakeInvoker) Call(ctx context.Context, server string, req mcp.Request) (mcp.Response, error) {
	f.mu.Lock()
	f.calls = append(f.calls, recordedCall{server: server, req: req, stream: false})
	f.mu.Unlock()
	if f.callFn != nil {
		return f.callFn(ctx, server, req)
	}
	return mcp.Response{
		JSONRPC: mcp.JSONRPCVersion,
		ID:      req.ID,
		Result:  json.RawMessage(`{"ok":true}`),
	}, nil
}

func (f *fakeInvoker) CallStream(ctx context.Context, server string, req mcp.Request, emit func(json.RawMessage) error) error {
	f.mu.Lock()
	f.calls = append(f.calls, recordedCall{server: server, req: req, stream: true})
	f.mu.Unlock()
	if f.streamFn != nil {
		return f.streamFn(ctx, server, req, emit)
	}
	return emit(json.RawMessage(`{"chunk":1}`))
}

func (f *fakeInvoker) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakeInvoker) last() recordedCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[len(f.calls)-1]
}

func setupTestRegistry() *registry.Registry {
	reg := registry.New()
	reg.SetServer("alpha", "", mcp.Capabilities{
		Tools:     []mcp.Tool{{Name: "search"}, {Name: "echo"}},
		Resources: []mcp.Resource{{URI: "file:///doc.md", Name: "doc"}},
		Prompts:   []mcp.Prompt{{Name: "summarize"}},
	})
	reg.SetServer("beta", "b_", mcp.Capabilities{
		Tools:     []mcp.Tool{{Name: "search"}},
		Resources: []mcp.Resource{{URI: "mem://note", Name: "note"}},
		Prompts:   []mcp.Prompt{{Name: "review"}},
	})
	return reg
}

func TestRouterLocalMethodsNeverSpawn(t *testing.T) {
	reg := setupTestRegistry()
	inv := &fakeInvoker{}
	r := New(reg, inv, observability.NewMetrics())

	tests := []struct {
		name   string
		req    mcp.Request
		verify func(t *testing.T, resp mcp.Response)
	}{
		{
			name: "initialize",
			req:  mcp.Request{JSONRPC: "2.0", ID: json.RawMessage(`1`), Method: "initialize", Params: json.RawMessage(`{"protocolVersion":"2025-03-26"}`)},
			verify: func(t *testing.T, resp mcp.Response) {
				var res mcp.InitializeResult
				if err := json.Unmarshal(resp.Result, &res); err != nil {
					t.Fatalf("unmarshal initialize: %v", err)
				}
				if res.ProtocolVersion != "2025-03-26" {
					t.Errorf("ProtocolVersion = %q, want 2025-03-26", res.ProtocolVersion)
				}
				if res.ServerInfo.Name != "nanogate" {
					t.Errorf("ServerInfo.Name = %q, want nanogate", res.ServerInfo.Name)
				}
				if res.Capabilities.Tools == nil || res.Capabilities.Resources == nil || res.Capabilities.Prompts == nil {
					t.Errorf("expected all capabilities advertised: %+v", res.Capabilities)
				}
			},
		},
		{
			name: "notifications/initialized",
			req:  mcp.Request{JSONRPC: "2.0", Method: "notifications/initialized"},
			verify: func(t *testing.T, resp mcp.Response) {
				if resp.Error != nil {
					t.Errorf("unexpected error: %v", resp.Error)
				}
			},
		},
		{
			name: "ping",
			req:  mcp.Request{JSONRPC: "2.0", ID: json.RawMessage(`2`), Method: "ping"},
			verify: func(t *testing.T, resp mcp.Response) {
				if string(resp.Result) != "{}" {
					t.Errorf("ping result = %s, want {}", resp.Result)
				}
			},
		},
		{
			name: "tools/list",
			req:  mcp.Request{JSONRPC: "2.0", ID: json.RawMessage(`3`), Method: "tools/list"},
			verify: func(t *testing.T, resp mcp.Response) {
				var res mcp.ListToolsResult
				if err := json.Unmarshal(resp.Result, &res); err != nil {
					t.Fatalf("unmarshal tools/list: %v", err)
				}
				if len(res.Tools) != 3 {
					t.Errorf("len(Tools) = %d, want 3", len(res.Tools))
				}
			},
		},
		{
			name: "resources/list",
			req:  mcp.Request{JSONRPC: "2.0", ID: json.RawMessage(`4`), Method: "resources/list"},
			verify: func(t *testing.T, resp mcp.Response) {
				var res mcp.ListResourcesResult
				if err := json.Unmarshal(resp.Result, &res); err != nil {
					t.Fatalf("unmarshal resources/list: %v", err)
				}
				if len(res.Resources) != 2 {
					t.Errorf("len(Resources) = %d, want 2", len(res.Resources))
				}
			},
		},
		{
			name: "prompts/list",
			req:  mcp.Request{JSONRPC: "2.0", ID: json.RawMessage(`5`), Method: "prompts/list"},
			verify: func(t *testing.T, resp mcp.Response) {
				var res mcp.ListPromptsResult
				if err := json.Unmarshal(resp.Result, &res); err != nil {
					t.Fatalf("unmarshal prompts/list: %v", err)
				}
				if len(res.Prompts) != 2 {
					t.Errorf("len(Prompts) = %d, want 2", len(res.Prompts))
				}
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := r.Handle(context.Background(), tc.req, nil)
			if err != nil {
				t.Fatalf("Handle error: %v", err)
			}
			if resp.Error != nil {
				t.Fatalf("unexpected RPCError: %v", resp.Error)
			}
			tc.verify(t, resp)
		})
	}

	if inv.count() != 0 {
		t.Fatalf("expected 0 invoker calls for local/list methods, got %d", inv.count())
	}
}

func TestRouterForwardingAndNamespaceStripping(t *testing.T) {
	reg := setupTestRegistry()

	tests := []struct {
		name       string
		req        mcp.Request
		stream     bool
		wantServer string
		wantField  string
		wantValue  string
		wantArgs   string
	}{
		{
			name:       "tools/call strips namespace and preserves arguments",
			req:        mcp.Request{JSONRPC: "2.0", ID: json.RawMessage(`10`), Method: "tools/call", Params: json.RawMessage(`{"name":"b_search","arguments":{"q":"go"}}`)},
			wantServer: "beta",
			wantField:  "name",
			wantValue:  "search",
			wantArgs:   `{"q":"go"}`,
		},
		{
			name:       "tools/call streaming uses CallStream",
			req:        mcp.Request{JSONRPC: "2.0", ID: json.RawMessage(`11`), Method: "tools/call", Params: json.RawMessage(`{"name":"echo","arguments":{"msg":"hi"}}`)},
			stream:     true,
			wantServer: "alpha",
			wantField:  "name",
			wantValue:  "echo",
		},
		{
			name:       "resources/read strips namespace from uri",
			req:        mcp.Request{JSONRPC: "2.0", ID: json.RawMessage(`12`), Method: "resources/read", Params: json.RawMessage(`{"uri":"b_mem://note"}`)},
			wantServer: "beta",
			wantField:  "uri",
			wantValue:  "mem://note",
		},
		{
			name:       "prompts/get strips namespace from name",
			req:        mcp.Request{JSONRPC: "2.0", ID: json.RawMessage(`13`), Method: "prompts/get", Params: json.RawMessage(`{"name":"b_review","arguments":{"lang":"go"}}`)},
			wantServer: "beta",
			wantField:  "name",
			wantValue:  "review",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			inv := &fakeInvoker{}
			metrics := observability.NewMetrics()
			r := New(reg, inv, metrics)

			var emitted []json.RawMessage
			var emit func(json.RawMessage) error
			if tc.stream {
				emit = func(msg json.RawMessage) error {
					emitted = append(emitted, msg)
					return nil
				}
			}

			resp, err := r.Handle(context.Background(), tc.req, emit)
			if err != nil {
				t.Fatalf("Handle error: %v", err)
			}
			if resp.Error != nil {
				t.Fatalf("unexpected RPCError: %v", resp.Error)
			}
			if inv.count() != 1 {
				t.Fatalf("invoker count = %d, want 1", inv.count())
			}

			call := inv.last()
			if call.server != tc.wantServer {
				t.Errorf("server = %q, want %q", call.server, tc.wantServer)
			}
			if call.stream != tc.stream {
				t.Errorf("stream = %v, want %v", call.stream, tc.stream)
			}

			var forwarded map[string]json.RawMessage
			if err := json.Unmarshal(call.req.Params, &forwarded); err != nil {
				t.Fatalf("unmarshal forwarded params: %v", err)
			}
			var gotVal string
			if err := json.Unmarshal(forwarded[tc.wantField], &gotVal); err != nil {
				t.Fatalf("unmarshal field %s: %v", tc.wantField, err)
			}
			if gotVal != tc.wantValue {
				t.Errorf("forwarded %s = %q, want %q", tc.wantField, gotVal, tc.wantValue)
			}
			if tc.wantArgs != "" && string(forwarded["arguments"]) != tc.wantArgs {
				t.Errorf("forwarded arguments = %s, want %s", forwarded["arguments"], tc.wantArgs)
			}
			if tc.stream && len(emitted) != 1 {
				t.Errorf("emitted len = %d, want 1", len(emitted))
			}

			snap := metrics.Snapshot()
			if snap.TotalRequests != 1 || snap.TotalErrors != 0 {
				t.Errorf("metrics = %+v, want 1 request and 0 errors", snap)
			}
		})
	}
}

func TestRouterErrorsAndMetrics(t *testing.T) {
	reg := setupTestRegistry()

	tests := []struct {
		name     string
		req      mcp.Request
		invErr   error
		wantCode int
	}{
		{
			name:     "unknown method",
			req:      mcp.Request{JSONRPC: "2.0", ID: json.RawMessage(`1`), Method: "bogus/method"},
			wantCode: mcp.MethodNotFound,
		},
		{
			name:     "unknown tool",
			req:      mcp.Request{JSONRPC: "2.0", ID: json.RawMessage(`2`), Method: "tools/call", Params: json.RawMessage(`{"name":"nope"}`)},
			wantCode: mcp.InvalidParams,
		},
		{
			name:     "unknown resource",
			req:      mcp.Request{JSONRPC: "2.0", ID: json.RawMessage(`3`), Method: "resources/read", Params: json.RawMessage(`{"uri":"file:///missing"}`)},
			wantCode: mcp.InvalidParams,
		},
		{
			name:     "unknown prompt",
			req:      mcp.Request{JSONRPC: "2.0", ID: json.RawMessage(`4`), Method: "prompts/get", Params: json.RawMessage(`{"name":"missing"}`)},
			wantCode: mcp.InvalidParams,
		},
		{
			name:     "missing params",
			req:      mcp.Request{JSONRPC: "2.0", ID: json.RawMessage(`5`), Method: "tools/call"},
			wantCode: mcp.InvalidParams,
		},
		{
			name:     "invoker failure",
			req:      mcp.Request{JSONRPC: "2.0", ID: json.RawMessage(`6`), Method: "tools/call", Params: json.RawMessage(`{"name":"echo"}`)},
			invErr:   errors.New("child crashed"),
			wantCode: mcp.InternalError,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			inv := &fakeInvoker{}
			if tc.invErr != nil {
				inv.callFn = func(context.Context, string, mcp.Request) (mcp.Response, error) {
					return mcp.Response{}, tc.invErr
				}
			}
			metrics := observability.NewMetrics()
			r := New(reg, inv, metrics)

			resp, err := r.Handle(context.Background(), tc.req, nil)
			if tc.invErr == nil && err != nil {
				t.Fatalf("unexpected Go error: %v", err)
			}
			if tc.invErr != nil && !errors.Is(err, tc.invErr) {
				t.Fatalf("err = %v, want %v", err, tc.invErr)
			}
			if resp.Error == nil {
				t.Fatal("expected RPCError, got nil")
			}
			if resp.Error.Code != tc.wantCode {
				t.Errorf("RPCError.Code = %d, want %d", resp.Error.Code, tc.wantCode)
			}
			if tc.invErr != nil {
				snap := metrics.Snapshot()
				if snap.TotalErrors != 1 {
					t.Errorf("TotalErrors = %d, want 1", snap.TotalErrors)
				}
			}
		})
	}
}

func TestRouterConcurrentDispatch(t *testing.T) {
	reg := setupTestRegistry()
	var counter atomic.Int64
	inv := &fakeInvoker{
		callFn: func(_ context.Context, _ string, req mcp.Request) (mcp.Response, error) {
			counter.Add(1)
			return mcp.Response{JSONRPC: mcp.JSONRPCVersion, ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		},
	}
	metrics := observability.NewMetrics()
	r := New(reg, inv, metrics)

	var wg sync.WaitGroup
	for i := range 50 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			req := mcp.Request{
				JSONRPC: "2.0",
				ID:      json.RawMessage(`1`),
				Method:  "tools/call",
				Params:  json.RawMessage(`{"name":"b_search"}`),
			}
			if id%2 == 0 {
				req = mcp.Request{JSONRPC: "2.0", ID: json.RawMessage(`2`), Method: "tools/list"}
			}
			resp, err := r.Handle(context.Background(), req, nil)
			if err != nil || resp.Error != nil {
				t.Errorf("concurrent Handle failed: err=%v rpcErr=%v", err, resp.Error)
			}
		}(i)
	}
	wg.Wait()

	if counter.Load() != 25 {
		t.Errorf("invoked count = %d, want 25", counter.Load())
	}
	if snap := metrics.Snapshot(); snap.TotalRequests != 25 {
		t.Errorf("TotalRequests = %d, want 25", snap.TotalRequests)
	}
}

func TestRouterInitializeNegotiationAndVersion(t *testing.T) {
	tests := []struct {
		name            string
		params          json.RawMessage
		overrideVersion string
		wantProto       string
		wantVersion     string
		wantErrCode     int
	}{
		{
			name:        "echoes client protocolVersion and dynamic build version",
			params:      json.RawMessage(`{"protocolVersion":"2025-03-26","clientInfo":{"name":"test-client","version":"1.0"}}`),
			wantProto:   "2025-03-26",
			wantVersion: resolveServerVersion(),
		},
		{
			name:        "rejects missing protocolVersion",
			params:      json.RawMessage(`{"clientInfo":{"name":"test-client","version":"1.0"}}`),
			wantErrCode: mcp.InvalidParams,
		},
		{
			name:        "rejects empty params",
			wantErrCode: mcp.InvalidParams,
		},
		{
			name:            "respects router version override",
			params:          json.RawMessage(`{"protocolVersion":"2025-06-18"}`),
			overrideVersion: "v1.2.3",
			wantProto:       "2025-06-18",
			wantVersion:     "v1.2.3",
		},
		{
			name:        "rejects invalid JSON params",
			params:      json.RawMessage(`{invalid`),
			wantErrCode: mcp.InvalidParams,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := New(nil, nil, nil)
			if tc.overrideVersion != "" {
				r.version = tc.overrideVersion
			}

			resp, err := r.Handle(context.Background(), mcp.Request{
				JSONRPC: mcp.JSONRPCVersion,
				ID:      json.RawMessage(`1`),
				Method:  "initialize",
				Params:  tc.params,
			}, nil)
			if err != nil {
				t.Fatalf("Handle error: %v", err)
			}

			if tc.wantErrCode != 0 {
				if resp.Error == nil || resp.Error.Code != tc.wantErrCode {
					t.Fatalf("Error = %+v, want code %d", resp.Error, tc.wantErrCode)
				}
				return
			}

			if resp.Error != nil {
				t.Fatalf("unexpected RPCError: %+v", resp.Error)
			}

			var res mcp.InitializeResult
			if err := json.Unmarshal(resp.Result, &res); err != nil {
				t.Fatalf("unmarshal InitializeResult: %v", err)
			}
			if res.ProtocolVersion != tc.wantProto {
				t.Errorf("ProtocolVersion = %q, want %q", res.ProtocolVersion, tc.wantProto)
			}
			if res.ServerInfo.Version == "0.1.0" {
				t.Errorf("ServerInfo.Version must not be hardcoded to 0.1.0")
			}
			if res.ServerInfo.Version != tc.wantVersion {
				t.Errorf("ServerInfo.Version = %q, want %q", res.ServerInfo.Version, tc.wantVersion)
			}
		})
	}
}

func TestRouterInitializeAdvertisesListChanged(t *testing.T) {
	tests := []struct {
		name   string
		req    mcp.Request
		verify func(t *testing.T, result json.RawMessage)
	}{
		{
			name: "initialize advertises listChanged for all capabilities",
			req: mcp.Request{
				JSONRPC: mcp.JSONRPCVersion,
				ID:      json.RawMessage(`1`),
				Method:  "initialize",
				Params:  json.RawMessage(`{"protocolVersion":"2025-03-26","clientInfo":{"name":"test-client","version":"1.0"}}`),
			},
			verify: func(t *testing.T, result json.RawMessage) {
				var res mcp.InitializeResult
				if err := json.Unmarshal(result, &res); err != nil {
					t.Fatalf("unmarshal initialize result: %v", err)
				}
				if res.Capabilities.Tools == nil || !res.Capabilities.Tools.ListChanged {
					t.Errorf("tools.listChanged not advertised: %+v", res.Capabilities.Tools)
				}
				if res.Capabilities.Resources == nil || !res.Capabilities.Resources.ListChanged {
					t.Errorf("resources.listChanged not advertised: %+v", res.Capabilities.Resources)
				}
				if res.Capabilities.Prompts == nil || !res.Capabilities.Prompts.ListChanged {
					t.Errorf("prompts.listChanged not advertised: %+v", res.Capabilities.Prompts)
				}
				// Assert the wire format too, since listChanged is omitempty.
				var raw struct {
					Capabilities struct {
						Tools     map[string]json.RawMessage `json:"tools"`
						Resources map[string]json.RawMessage `json:"resources"`
						Prompts   map[string]json.RawMessage `json:"prompts"`
					} `json:"capabilities"`
				}
				if err := json.Unmarshal(result, &raw); err != nil {
					t.Fatalf("unmarshal raw initialize result: %v", err)
				}
				for name, caps := range map[string]map[string]json.RawMessage{
					"tools":     raw.Capabilities.Tools,
					"resources": raw.Capabilities.Resources,
					"prompts":   raw.Capabilities.Prompts,
				} {
					if got := string(caps["listChanged"]); got != "true" {
						t.Errorf("%s.listChanged = %s, want true", name, got)
					}
				}
			},
		},
		{
			name: "tools/list still works",
			req:  mcp.Request{JSONRPC: mcp.JSONRPCVersion, ID: json.RawMessage(`2`), Method: "tools/list"},
			verify: func(t *testing.T, result json.RawMessage) {
				var res mcp.ListToolsResult
				if err := json.Unmarshal(result, &res); err != nil {
					t.Fatalf("unmarshal tools/list result: %v", err)
				}
				if len(res.Tools) != 3 {
					t.Errorf("len(Tools) = %d, want 3", len(res.Tools))
				}
			},
		},
		{
			name: "resources/list still works",
			req:  mcp.Request{JSONRPC: mcp.JSONRPCVersion, ID: json.RawMessage(`3`), Method: "resources/list"},
			verify: func(t *testing.T, result json.RawMessage) {
				var res mcp.ListResourcesResult
				if err := json.Unmarshal(result, &res); err != nil {
					t.Fatalf("unmarshal resources/list result: %v", err)
				}
				if len(res.Resources) != 2 {
					t.Errorf("len(Resources) = %d, want 2", len(res.Resources))
				}
			},
		},
		{
			name: "prompts/list still works",
			req:  mcp.Request{JSONRPC: mcp.JSONRPCVersion, ID: json.RawMessage(`4`), Method: "prompts/list"},
			verify: func(t *testing.T, result json.RawMessage) {
				var res mcp.ListPromptsResult
				if err := json.Unmarshal(result, &res); err != nil {
					t.Fatalf("unmarshal prompts/list result: %v", err)
				}
				if len(res.Prompts) != 2 {
					t.Errorf("len(Prompts) = %d, want 2", len(res.Prompts))
				}
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			inv := &fakeInvoker{}
			r := New(setupTestRegistry(), inv, nil)
			resp, err := r.Handle(context.Background(), tc.req, nil)
			if err != nil {
				t.Fatalf("Handle error: %v", err)
			}
			if resp.Error != nil {
				t.Fatalf("unexpected RPCError: %+v", resp.Error)
			}
			tc.verify(t, resp.Result)
			if got := inv.count(); got != 0 {
				t.Errorf("invoker calls = %d, want 0 for local methods", got)
			}
		})
	}
}

type fakeTokenSaver struct{}

func (fakeTokenSaver) CompactResult(_ context.Context, _ string, _ json.RawMessage) json.RawMessage {
	return json.RawMessage(`{"content":[{"type":"text","text":"compacted"}]}`)
}

func TestRouterTokenSaver(t *testing.T) {
	inv := &fakeInvoker{
		callFn: func(_ context.Context, _ string, _ mcp.Request) (mcp.Response, error) {
			return mcp.Response{
				JSONRPC: mcp.JSONRPCVersion,
				Result:  json.RawMessage(`{"content":[{"type":"text","text":"verbose output"}]}`),
			}, nil
		},
	}
	r := New(setupTestRegistry(), inv, nil)
	r.SetTokenSaver(fakeTokenSaver{})

	req := mcp.Request{
		JSONRPC: mcp.JSONRPCVersion,
		ID:      json.RawMessage(`1`),
		Method:  "tools/call",
		Params:  json.RawMessage(`{"name":"echo","arguments":{}}`),
	}
	resp, err := r.Handle(context.Background(), req, nil)
	if err != nil {
		t.Fatalf("Handle error: %v", err)
	}
	if resp.Error != nil {
		t.Fatalf("unexpected RPC error: %+v", resp.Error)
	}
	if string(resp.Result) != `{"content":[{"type":"text","text":"compacted"}]}` {
		t.Fatalf("got %s, want compacted result", resp.Result)
	}
}
