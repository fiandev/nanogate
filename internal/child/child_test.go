package child

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fiandev/nanogate/internal/config"
	"github.com/fiandev/nanogate/internal/mcp"
	"github.com/fiandev/nanogate/internal/observability"
	"github.com/fiandev/nanogate/internal/optimize"
)

type fakeClient struct {
	startFn      func(context.Context) error
	callFn       func(context.Context, mcp.Request) (mcp.Response, error)
	callStreamFn func(context.Context, mcp.Request, func(json.RawMessage) error) error
	notifyFn     func(context.Context, mcp.Notification) error
	closeFn      func() error

	starts atomic.Int32
	closes atomic.Int32
}

func (f *fakeClient) Start(ctx context.Context) error {
	f.starts.Add(1)
	if f.startFn != nil {
		return f.startFn(ctx)
	}
	return nil
}

func (f *fakeClient) Call(ctx context.Context, req mcp.Request) (mcp.Response, error) {
	if f.callFn != nil {
		return f.callFn(ctx, req)
	}
	return mcp.Response{JSONRPC: mcp.JSONRPCVersion, ID: req.ID, Result: json.RawMessage(`{}`)}, nil
}

func (f *fakeClient) CallStream(ctx context.Context, req mcp.Request, onChunk func(json.RawMessage) error) error {
	if f.callStreamFn != nil {
		return f.callStreamFn(ctx, req, onChunk)
	}
	if onChunk != nil {
		return onChunk(json.RawMessage(`{"ok":true}`))
	}
	return nil
}

func (f *fakeClient) Notify(ctx context.Context, notif mcp.Notification) error {
	if f.notifyFn != nil {
		return f.notifyFn(ctx, notif)
	}
	return nil
}

func (f *fakeClient) Close() error {
	f.closes.Add(1)
	if f.closeFn != nil {
		return f.closeFn()
	}
	return nil
}

func boolPtr(b bool) *bool { return &b }

func testConfig(servers ...config.Server) *config.Config {
	return &config.Config{
		Gateway: config.Gateway{
			NorthboundProtocol: "stdio",
			Optimization:       config.Optimization{IdleTimeoutSeconds: 300},
		},
		MCPServers: servers,
	}
}

func TestSingleflightLazySpawn(t *testing.T) {
	tests := []struct {
		name       string
		useStream  bool
		concurrent int
	}{
		{name: "concurrent Call", useStream: false, concurrent: 20},
		{name: "concurrent CallStream", useStream: true, concurrent: 20},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var factoryCalls atomic.Int32
			var startCalls atomic.Int32
			startGate := make(chan struct{})

			cfg := testConfig(config.Server{
				Name:     "lazy",
				Protocol: "stdio",
				Command:  "echo",
				LazyLoad: boolPtr(true),
			})
			metrics := observability.NewMetrics()
			mgr, err := NewManager(cfg, func(s config.Server) (Client, error) {
				factoryCalls.Add(1)
				return &fakeClient{
					startFn: func(ctx context.Context) error {
						startCalls.Add(1)
						<-startGate
						return nil
					},
				}, nil
			}, metrics, nil)
			if err != nil {
				t.Fatalf("NewManager: %v", err)
			}
			defer mgr.Close()

			if st, ok := mgr.State("lazy"); !ok || st != StateStopped {
				t.Fatalf("initial state = (%q, %v), want (%q, true)", st, ok, StateStopped)
			}

			var wg sync.WaitGroup
			errs := make(chan error, tc.concurrent)
			for i := 0; i < tc.concurrent; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					req := mcp.Request{JSONRPC: mcp.JSONRPCVersion, ID: json.RawMessage("1"), Method: "tools/call"}
					if tc.useStream {
						errs <- mgr.CallStream(context.Background(), "lazy", req, func(json.RawMessage) error { return nil })
					} else {
						_, callErr := mgr.Call(context.Background(), "lazy", req)
						errs <- callErr
					}
				}()
			}

			// Allow goroutines to queue on Start, then release the singleflight gate.
			time.Sleep(15 * time.Millisecond)
			close(startGate)
			wg.Wait()
			close(errs)

			for callErr := range errs {
				if callErr != nil {
					t.Fatalf("unexpected call error: %v", callErr)
				}
			}

			if got := factoryCalls.Load(); got != 1 {
				t.Fatalf("factoryCalls = %d, want 1", got)
			}
			if got := startCalls.Load(); got != 1 {
				t.Fatalf("startCalls = %d, want 1", got)
			}
			snap := metrics.Snapshot()
			if snap.ActiveChildren != 1 {
				t.Fatalf("ActiveChildren = %d, want 1", snap.ActiveChildren)
			}
			if snap.TotalRequests != uint64(tc.concurrent) {
				t.Fatalf("TotalRequests = %d, want %d", snap.TotalRequests, tc.concurrent)
			}
		})
	}
}

func TestIdlePruningAndRespawn(t *testing.T) {
	var spawns atomic.Int32
	var closes atomic.Int32

	cfg := testConfig(
		config.Server{Name: "lazy", Protocol: "stdio", Command: "echo", LazyLoad: boolPtr(true)},
		config.Server{Name: "eager", Protocol: "http", URL: "http://localhost:9999", LazyLoad: boolPtr(false)},
	)
	metrics := observability.NewMetrics()
	mgr, err := NewManager(
		cfg,
		func(s config.Server) (Client, error) {
			return &fakeClient{
				startFn: func(context.Context) error { spawns.Add(1); return nil },
				closeFn: func() error { closes.Add(1); return nil },
			}, nil
		},
		metrics,
		nil,
		WithIdleTimeout(25*time.Millisecond),
		WithReaperInterval(5*time.Millisecond),
	)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mgr.Start(ctx)
	defer mgr.Close()

	// Eager server started on Start(); lazy server is still stopped.
	if st, _ := mgr.State("eager"); st != StateRunning {
		t.Fatalf("eager state = %q, want %q", st, StateRunning)
	}
	if st, _ := mgr.State("lazy"); st != StateStopped {
		t.Fatalf("lazy state = %q, want %q", st, StateStopped)
	}

	// Call lazy server -> spawns it.
	if _, err := mgr.Call(ctx, "lazy", mcp.Request{JSONRPC: mcp.JSONRPCVersion, ID: json.RawMessage("1"), Method: "ping"}); err != nil {
		t.Fatalf("Call lazy: %v", err)
	}
	if st, _ := mgr.State("lazy"); st != StateRunning {
		t.Fatalf("lazy state after call = %q, want %q", st, StateRunning)
	}

	// Wait for reaper to prune idle lazy server, while eager stays running.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if st, _ := mgr.State("lazy"); st == StateStopped {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	if st, _ := mgr.State("lazy"); st != StateStopped {
		t.Fatalf("lazy state after idle = %q, want %q", st, StateStopped)
	}
	if st, _ := mgr.State("eager"); st != StateRunning {
		t.Fatalf("eager state after idle = %q, want %q (must not be pruned)", st, StateRunning)
	}

	snap := metrics.Snapshot()
	if snap.ActiveChildren != 1 {
		t.Fatalf("ActiveChildren = %d, want 1", snap.ActiveChildren)
	}
	if snap.RAMSavedBytes != uint64(optimize.EstimatedRAMSavedBytes(1)) {
		t.Fatalf("RAMSavedBytes = %d, want %d", snap.RAMSavedBytes, optimize.EstimatedRAMSavedBytes(1))
	}

	// Next call respawns lazy server.
	if _, err := mgr.Call(ctx, "lazy", mcp.Request{JSONRPC: mcp.JSONRPCVersion, ID: json.RawMessage("2"), Method: "ping"}); err != nil {
		t.Fatalf("respawn Call lazy: %v", err)
	}
	if st, _ := mgr.State("lazy"); st != StateRunning {
		t.Fatalf("lazy state after respawn = %q, want %q", st, StateRunning)
	}
	if spawns.Load() != 3 { // 1 eager + 2 lazy
		t.Fatalf("spawns = %d, want 3", spawns.Load())
	}
	if closes.Load() < 1 {
		t.Fatalf("closes = %d, want >= 1", closes.Load())
	}
}

func TestInFlightProtection(t *testing.T) {
	inFlightStarted := make(chan struct{})
	releaseCall := make(chan struct{})

	cfg := testConfig(config.Server{
		Name:     "slow",
		Protocol: "stdio",
		Command:  "echo",
		LazyLoad: boolPtr(true),
	})
	mgr, err := NewManager(
		cfg,
		func(s config.Server) (Client, error) {
			return &fakeClient{
				callFn: func(ctx context.Context, req mcp.Request) (mcp.Response, error) {
					close(inFlightStarted)
					<-releaseCall
					return mcp.Response{JSONRPC: mcp.JSONRPCVersion, ID: req.ID}, nil
				},
			}, nil
		},
		nil,
		nil,
		WithIdleTimeout(20*time.Millisecond),
		WithReaperInterval(5*time.Millisecond),
	)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mgr.Start(ctx)
	defer mgr.Close()

	done := make(chan error, 1)
	go func() {
		_, callErr := mgr.Call(ctx, "slow", mcp.Request{JSONRPC: mcp.JSONRPCVersion, ID: json.RawMessage("1"), Method: "slow/op"})
		done <- callErr
	}()

	<-inFlightStarted
	// Wait longer than idleTimeout + multiple reaper ticks while call is in-flight.
	time.Sleep(60 * time.Millisecond)

	if st, _ := mgr.State("slow"); st != StateRunning {
		t.Fatalf("state during in-flight call = %q, want %q", st, StateRunning)
	}

	close(releaseCall)
	if err := <-done; err != nil {
		t.Fatalf("in-flight Call error: %v", err)
	}

	// Now that call completed, reaper should prune it after idleTimeout.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if st, _ := mgr.State("slow"); st == StateStopped {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if st, _ := mgr.State("slow"); st != StateStopped {
		t.Fatalf("state after in-flight completion + idle = %q, want %q", st, StateStopped)
	}
}

func TestFaultIsolationAndRespawn(t *testing.T) {
	tests := []struct {
		name      string
		failStart bool
		failCall  bool
	}{
		{name: "call transport error isolates and respawns", failCall: true},
		{name: "start error isolates and respawns", failStart: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var attempt atomic.Int32
			var closes atomic.Int32

			cfg := testConfig(config.Server{
				Name:     "flaky",
				Protocol: "stdio",
				Command:  "echo",
				LazyLoad: boolPtr(true),
			})
			metrics := observability.NewMetrics()
			mgr, err := NewManager(cfg, func(s config.Server) (Client, error) {
				n := attempt.Add(1)
				return &fakeClient{
					startFn: func(context.Context) error {
						if tc.failStart && n == 1 {
							return errors.New("exec failed")
						}
						return nil
					},
					callFn: func(ctx context.Context, req mcp.Request) (mcp.Response, error) {
						if tc.failCall && n == 1 {
							return mcp.Response{}, errors.New("broken pipe")
						}
						return mcp.Response{JSONRPC: mcp.JSONRPCVersion, ID: req.ID, Result: json.RawMessage(`{"ok":true}`)}, nil
					},
					closeFn: func() error {
						closes.Add(1)
						return nil
					},
				}, nil
			}, metrics, nil)
			if err != nil {
				t.Fatalf("NewManager: %v", err)
			}
			defer mgr.Close()

			req := mcp.Request{JSONRPC: mcp.JSONRPCVersion, ID: json.RawMessage("1"), Method: "tools/call"}
			if _, err := mgr.Call(context.Background(), "flaky", req); err == nil {
				t.Fatal("expected error on first attempt, got nil")
			}

			if st, _ := mgr.State("flaky"); st != StateFailed {
				t.Fatalf("state after failure = %q, want %q", st, StateFailed)
			}
			if closes.Load() < 1 {
				t.Fatalf("closes = %d, want >= 1", closes.Load())
			}

			// Second attempt respawns and succeeds.
			resp, err := mgr.Call(context.Background(), "flaky", req)
			if err != nil {
				t.Fatalf("respawn Call failed: %v", err)
			}
			if string(resp.Result) != `{"ok":true}` {
				t.Fatalf("resp.Result = %s, want {\"ok\":true}", resp.Result)
			}
			if st, _ := mgr.State("flaky"); st != StateRunning {
				t.Fatalf("state after respawn = %q, want %q", st, StateRunning)
			}
			snap := metrics.Snapshot()
			if snap.Children["flaky"].Errors != 1 || snap.Children["flaky"].Requests != 2 {
				t.Fatalf("metrics = %+v, want 2 requests / 1 error", snap.Children["flaky"])
			}
		})
	}
}

func TestProbe(t *testing.T) {
	tests := []struct {
		name          string
		lazy          bool
		callFn        func(context.Context, mcp.Request) (mcp.Response, error)
		wantTools     int
		wantResources int
		wantPrompts   int
		wantState     State
		wantErr       bool
	}{
		{
			name: "full capabilities lazy stops immediately",
			lazy: true,
			callFn: func(_ context.Context, req mcp.Request) (mcp.Response, error) {
				switch req.Method {
				case "tools/list":
					return mcp.Response{JSONRPC: mcp.JSONRPCVersion, ID: req.ID, Result: json.RawMessage(`{"tools":[{"name":"search","inputSchema":{}}]}`)}, nil
				case "resources/list":
					return mcp.Response{JSONRPC: mcp.JSONRPCVersion, ID: req.ID, Result: json.RawMessage(`{"resources":[{"uri":"file:///a","name":"a"}]}`)}, nil
				case "prompts/list":
					return mcp.Response{JSONRPC: mcp.JSONRPCVersion, ID: req.ID, Result: json.RawMessage(`{"prompts":[{"name":"summarize"}]}`)}, nil
				default:
					return mcp.Response{JSONRPC: mcp.JSONRPCVersion, ID: req.ID, Error: mcp.NewMethodNotFound(req.Method)}, nil
				}
			},
			wantTools:     1,
			wantResources: 1,
			wantPrompts:   1,
			wantState:     StateStopped,
		},
		{
			name: "ignores MethodNotFound for unsupported capabilities",
			lazy: true,
			callFn: func(_ context.Context, req mcp.Request) (mcp.Response, error) {
				if req.Method == "tools/list" {
					return mcp.Response{JSONRPC: mcp.JSONRPCVersion, ID: req.ID, Result: json.RawMessage(`{"tools":[{"name":"ping","inputSchema":{}}]}`)}, nil
				}
				return mcp.Response{JSONRPC: mcp.JSONRPCVersion, ID: req.ID, Error: mcp.NewMethodNotFound(req.Method)}, nil
			},
			wantTools: 1,
			wantState: StateStopped,
		},
		{
			name: "eager server stays running after Probe",
			lazy: false,
			callFn: func(_ context.Context, req mcp.Request) (mcp.Response, error) {
				return mcp.Response{JSONRPC: mcp.JSONRPCVersion, ID: req.ID, Error: mcp.NewMethodNotFound(req.Method)}, nil
			},
			wantState: StateRunning,
		},
		{
			name: "transport error isolates child",
			lazy: true,
			callFn: func(_ context.Context, req mcp.Request) (mcp.Response, error) {
				return mcp.Response{}, errors.New("eof")
			},
			wantState: StateFailed,
			wantErr:   true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := testConfig(config.Server{
				Name:     "srv",
				Protocol: "stdio",
				Command:  "echo",
				LazyLoad: boolPtr(tc.lazy),
			})
			mgr, err := NewManager(cfg, func(config.Server) (Client, error) {
				return &fakeClient{callFn: tc.callFn}, nil
			}, nil, nil)
			if err != nil {
				t.Fatalf("NewManager: %v", err)
			}
			defer mgr.Close()

			caps, err := mgr.Probe(context.Background(), "srv")
			if (err != nil) != tc.wantErr {
				t.Fatalf("Probe err = %v, wantErr = %v", err, tc.wantErr)
			}
			if len(caps.Tools) != tc.wantTools || len(caps.Resources) != tc.wantResources || len(caps.Prompts) != tc.wantPrompts {
				t.Fatalf("caps = %+v, want tools=%d resources=%d prompts=%d", caps, tc.wantTools, tc.wantResources, tc.wantPrompts)
			}
			if st, _ := mgr.State("srv"); st != tc.wantState {
				t.Fatalf("state after Probe = %q, want %q", st, tc.wantState)
			}
		})
	}
}
