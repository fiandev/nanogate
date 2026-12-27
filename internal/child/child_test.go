package child

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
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
			Protocol:     "stdio",
			Optimization: config.Optimization{IdleTimeoutSeconds: 300},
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

	// stopIdle publishes the state before refreshing the metrics snapshot;
	// poll briefly so the assertion cannot land in that small window.
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if snap := metrics.Snapshot(); snap.ActiveChildren == 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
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
			name: "ignores RPC error for optional resources/prompts",
			lazy: true,
			callFn: func(_ context.Context, req mcp.Request) (mcp.Response, error) {
				switch req.Method {
				case "tools/list":
					return mcp.Response{JSONRPC: mcp.JSONRPCVersion, ID: req.ID, Result: json.RawMessage(`{"tools":[{"name":"ping","inputSchema":{}}]}`)}, nil
				case "prompts/list":
					return mcp.Response{JSONRPC: mcp.JSONRPCVersion, ID: req.ID, Error: &mcp.RPCError{Code: -32000, Message: "Prompts List error"}}, nil
				default:
					return mcp.Response{JSONRPC: mcp.JSONRPCVersion, ID: req.ID, Error: &mcp.RPCError{Code: -32000, Message: "Resources List error"}}, nil
				}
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

func TestProbeAndCloseAlwaysStops(t *testing.T) {
	tests := []struct {
		name      string
		callFn    func(context.Context, mcp.Request) (mcp.Response, error)
		wantTools int
		wantErr   bool
	}{
		{
			name: "eager server stops immediately after ProbeAndClose",
			callFn: func(_ context.Context, req mcp.Request) (mcp.Response, error) {
				if req.Method == "tools/list" {
					return mcp.Response{JSONRPC: mcp.JSONRPCVersion, ID: req.ID, Result: json.RawMessage(`{"tools":[{"name":"open","inputSchema":{}}]}`)}, nil
				}
				return mcp.Response{JSONRPC: mcp.JSONRPCVersion, ID: req.ID, Error: mcp.NewMethodNotFound(req.Method)}, nil
			},
			wantTools: 1,
		},
		{
			name: "stops immediately on RPC error",
			callFn: func(_ context.Context, req mcp.Request) (mcp.Response, error) {
				return mcp.Response{JSONRPC: mcp.JSONRPCVersion, ID: req.ID, Error: mcp.NewInternalError("boom")}, nil
			},
			wantErr: true,
		},
		{
			name: "stops immediately on invalid JSON result",
			callFn: func(_ context.Context, req mcp.Request) (mcp.Response, error) {
				if req.Method == "tools/list" {
					return mcp.Response{JSONRPC: mcp.JSONRPCVersion, ID: req.ID, Result: json.RawMessage(`{bad`)}, nil
				}
				return mcp.Response{JSONRPC: mcp.JSONRPCVersion, ID: req.ID, Error: mcp.NewMethodNotFound(req.Method)}, nil
			},
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := testConfig(config.Server{
				Name:     "eager",
				Protocol: "stdio",
				Command:  "echo",
				LazyLoad: boolPtr(false),
			})
			fc := &fakeClient{callFn: tc.callFn}
			mgr, err := NewManager(cfg, func(config.Server) (Client, error) {
				return fc, nil
			}, nil, nil)
			if err != nil {
				t.Fatalf("NewManager: %v", err)
			}
			defer mgr.Close()

			caps, err := mgr.ProbeAndClose(context.Background(), "eager")
			if (err != nil) != tc.wantErr {
				t.Fatalf("ProbeAndClose err = %v, wantErr = %v", err, tc.wantErr)
			}
			if len(caps.Tools) != tc.wantTools {
				t.Fatalf("tools = %d, want %d", len(caps.Tools), tc.wantTools)
			}
			if st, _ := mgr.State("eager"); st != StateStopped {
				t.Fatalf("state after ProbeAndClose = %q, want stopped", st)
			}
			if fc.closes.Load() != 1 {
				t.Fatalf("closes = %d, want 1", fc.closes.Load())
			}
		})
	}
}

func TestProbeStartHonorsCallerContext(t *testing.T) {
	tests := []struct {
		name    string
		ctxFn   func() (context.Context, context.CancelFunc)
		wantErr error
	}{
		{
			name: "caller deadline bounds the initialize handshake",
			ctxFn: func() (context.Context, context.CancelFunc) {
				return context.WithTimeout(context.Background(), 40*time.Millisecond)
			},
			wantErr: context.DeadlineExceeded,
		},
		{
			name: "caller cancellation bounds the initialize handshake",
			ctxFn: func() (context.Context, context.CancelFunc) {
				ctx, cancel := context.WithCancel(context.Background())
				go func() {
					time.Sleep(40 * time.Millisecond)
					cancel()
				}()
				return ctx, cancel
			},
			wantErr: context.Canceled,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var started atomic.Bool
			cfg := testConfig(config.Server{
				Name: "blocked", Protocol: "stdio", Command: "echo", LazyLoad: boolPtr(true),
			})
			mgr, err := NewManager(cfg, func(config.Server) (Client, error) {
				return &fakeClient{
					startFn: func(ctx context.Context) error {
						started.Store(true)
						<-ctx.Done()
						return ctx.Err()
					},
				}, nil
			}, nil, nil)
			if err != nil {
				t.Fatalf("NewManager: %v", err)
			}
			defer mgr.Close()

			ctx, cancel := tc.ctxFn()
			defer cancel()
			start := time.Now()
			if _, err := mgr.Probe(ctx, "blocked"); !errors.Is(err, tc.wantErr) {
				t.Fatalf("Probe error = %v, want %v", err, tc.wantErr)
			}
			if elapsed := time.Since(start); elapsed > time.Second {
				t.Fatalf("Probe took %s, want a promptly bounded start", elapsed)
			}
			if !started.Load() {
				t.Fatal("fake client Start was never called")
			}
		})
	}
}

func waitForState(t *testing.T, mgr *Manager, server string, want State) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if st, ok := mgr.State(server); ok && st == want {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	st, ok := mgr.State(server)
	t.Fatalf("state of %s = (%q, %v), want (%q, true)", server, st, ok, want)
}

func TestRetireDrainsInFlight(t *testing.T) {
	tests := []struct {
		name string
		op   func(context.Context, *Manager) error
	}{
		{
			name: "Call",
			op: func(ctx context.Context, m *Manager) error {
				_, err := m.Call(ctx, "slow", mcp.Request{JSONRPC: mcp.JSONRPCVersion, ID: json.RawMessage("2"), Method: "ping"})
				return err
			},
		},
		{
			name: "CallStream",
			op: func(ctx context.Context, m *Manager) error {
				return m.CallStream(ctx, "slow", mcp.Request{JSONRPC: mcp.JSONRPCVersion, ID: json.RawMessage("2"), Method: "ping"}, func(json.RawMessage) error { return nil })
			},
		},
		{
			name: "Notify",
			op: func(ctx context.Context, m *Manager) error {
				return m.Notify(ctx, "slow", mcp.Notification{JSONRPC: mcp.JSONRPCVersion, Method: "ping"})
			},
		},
		{
			name: "Probe",
			op: func(ctx context.Context, m *Manager) error {
				_, err := m.Probe(ctx, "slow")
				return err
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			callStarted := make(chan struct{}, 1)
			releaseCall := make(chan struct{})
			var closes atomic.Int32

			cfg := testConfig(config.Server{Name: "slow", Protocol: "stdio", Command: "echo", LazyLoad: boolPtr(true)})
			metrics := observability.NewMetrics()
			mgr, err := NewManager(cfg, func(config.Server) (Client, error) {
				return &fakeClient{
					callFn: func(ctx context.Context, req mcp.Request) (mcp.Response, error) {
						select {
						case callStarted <- struct{}{}:
						default:
						}
						<-releaseCall
						return mcp.Response{JSONRPC: mcp.JSONRPCVersion, ID: req.ID, Result: json.RawMessage(`{}`)}, nil
					},
					closeFn: func() error { closes.Add(1); return nil },
				}, nil
			}, metrics, nil)
			if err != nil {
				t.Fatalf("NewManager: %v", err)
			}
			defer mgr.Close()

			req := mcp.Request{JSONRPC: mcp.JSONRPCVersion, ID: json.RawMessage("1"), Method: "slow/op"}
			callDone := make(chan error, 1)
			go func() {
				_, callErr := mgr.Call(context.Background(), "slow", req)
				callDone <- callErr
			}()
			select {
			case <-callStarted:
			case <-time.After(2 * time.Second):
				t.Fatal("in-flight call never started")
			}

			retireDone := make(chan error, 1)
			go func() { retireDone <- mgr.Retire(context.Background(), "slow") }()

			waitForState(t, mgr, "slow", StateDraining)
			if got := closes.Load(); got != 0 {
				t.Fatalf("closes during drain = %d, want 0 (no forced close)", got)
			}
			select {
			case err := <-retireDone:
				t.Fatalf("Retire returned before in-flight call finished: %v", err)
			default:
			}

			if err := tc.op(context.Background(), mgr); !errors.Is(err, ErrServerDraining) {
				t.Fatalf("%s while draining error = %v, want ErrServerDraining", tc.name, err)
			}

			close(releaseCall)
			select {
			case err := <-callDone:
				if err != nil {
					t.Fatalf("in-flight Call error: %v", err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("in-flight call was blocked by Retire")
			}
			select {
			case err := <-retireDone:
				if err != nil {
					t.Fatalf("Retire error: %v", err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("Retire did not finish after drain")
			}

			if got := closes.Load(); got != 1 {
				t.Fatalf("closes after Retire = %d, want 1", got)
			}
			if _, ok := mgr.State("slow"); ok {
				t.Fatal("retired server still present in State")
			}
			if snap := metrics.Snapshot(); snap.ActiveChildren != 0 {
				t.Fatalf("ActiveChildren after Retire = %d, want 0", snap.ActiveChildren)
			}
		})
	}
}

func TestRetireCanceledWaitsForInFlightCall(t *testing.T) {
	callStarted := make(chan struct{}, 1)
	releaseCall := make(chan struct{})
	var closes atomic.Int32

	cfg := testConfig(config.Server{Name: "slow", Protocol: "stdio", Command: "echo", LazyLoad: boolPtr(true)})
	mgr, err := NewManager(cfg, func(config.Server) (Client, error) {
		return &fakeClient{
			callFn: func(ctx context.Context, req mcp.Request) (mcp.Response, error) {
				select {
				case callStarted <- struct{}{}:
				default:
				}
				<-releaseCall
				return mcp.Response{JSONRPC: mcp.JSONRPCVersion, ID: req.ID}, nil
			},
			closeFn: func() error { closes.Add(1); return nil },
		}, nil
	}, nil, nil)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Close()

	callDone := make(chan error, 1)
	go func() {
		_, callErr := mgr.Call(context.Background(), "slow", mcp.Request{JSONRPC: mcp.JSONRPCVersion, ID: json.RawMessage("1"), Method: "slow/op"})
		callDone <- callErr
	}()
	<-callStarted

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := mgr.Retire(ctx, "slow"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Retire with canceled ctx error = %v, want DeadlineExceeded", err)
	}
	// A canceled drain must not orphan a permanently draining entry: the
	// server is usable again and a later Retire can retry.
	if st, ok := mgr.State("slow"); !ok || st == StateDraining {
		t.Fatalf("state after canceled Retire = (%q, %v), want a usable non-draining entry", st, ok)
	}
	if got := closes.Load(); got != 0 {
		t.Fatalf("closes after canceled Retire = %d, want 0", got)
	}

	close(releaseCall)
	if err := <-callDone; err != nil {
		t.Fatalf("in-flight Call error: %v", err)
	}
	if _, err := mgr.Call(context.Background(), "slow", mcp.Request{
		JSONRPC: mcp.JSONRPCVersion, ID: json.RawMessage("2"), Method: "ping",
	}); err != nil {
		t.Fatalf("Call after canceled Retire: %v", err)
	}
	if err := mgr.Retire(context.Background(), "slow"); err != nil {
		t.Fatalf("second Retire: %v", err)
	}
	if got := closes.Load(); got != 1 {
		t.Fatalf("closes after completed Retire = %d, want 1", got)
	}
	// The removed name can be registered again without a duplicate error.
	if err := mgr.Add(config.Server{Name: "slow", Protocol: "stdio", Command: "echo", LazyLoad: boolPtr(true)}); err != nil {
		t.Fatalf("Add after complete Retire: %v", err)
	}
}

func TestRetireCloseErrorRemovesEntry(t *testing.T) {
	closeErr := errors.New("close failed")
	cfg := testConfig(config.Server{Name: "srv", Protocol: "stdio", Command: "echo", LazyLoad: boolPtr(true)})
	mgr, err := NewManager(cfg, func(config.Server) (Client, error) {
		return &fakeClient{closeFn: func() error { return closeErr }}, nil
	}, nil, nil)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Close()

	if _, err := mgr.Call(context.Background(), "srv", mcp.Request{
		JSONRPC: mcp.JSONRPCVersion, ID: json.RawMessage("1"), Method: "ping",
	}); err != nil {
		t.Fatalf("Call: %v", err)
	}
	if err := mgr.Retire(context.Background(), "srv"); !errors.Is(err, closeErr) {
		t.Fatalf("Retire error = %v, want close error", err)
	}
	if _, ok := mgr.State("srv"); ok {
		t.Fatal("server with failed Close is still registered")
	}
	// No half-retired entry may remain: callers can re-register the name.
	if err := mgr.Add(config.Server{Name: "srv", Protocol: "stdio", Command: "echo", LazyLoad: boolPtr(true)}); err != nil {
		t.Fatalf("Add after failed Close: %v", err)
	}
}

func TestAddDuplicateAndRetireUnknown(t *testing.T) {
	tests := []struct {
		name    string
		run     func(*Manager) error
		wantMsg string
	}{
		{
			name: "duplicate Add",
			run: func(m *Manager) error {
				return m.Add(config.Server{Name: "srv", Protocol: "stdio", Command: "echo"})
			},
			wantMsg: "already exists",
		},
		{
			name: "unknown Retire",
			run: func(m *Manager) error {
				return m.Retire(context.Background(), "missing")
			},
			wantMsg: "unknown server",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := testConfig(config.Server{Name: "srv", Protocol: "stdio", Command: "echo", LazyLoad: boolPtr(true)})
			mgr, err := NewManager(cfg, func(config.Server) (Client, error) { return &fakeClient{}, nil }, nil, nil)
			if err != nil {
				t.Fatalf("NewManager: %v", err)
			}
			defer mgr.Close()

			err = tc.run(mgr)
			if err == nil || !strings.Contains(err.Error(), tc.wantMsg) {
				t.Fatalf("error = %v, want error containing %q", err, tc.wantMsg)
			}
		})
	}
}

func TestAddNewServerIsUsable(t *testing.T) {
	mgr, err := NewManager(testConfig(), func(config.Server) (Client, error) {
		return &fakeClient{callFn: func(_ context.Context, req mcp.Request) (mcp.Response, error) {
			return mcp.Response{JSONRPC: mcp.JSONRPCVersion, ID: req.ID, Result: json.RawMessage(`{"tools":[{"name":"search","inputSchema":{}}]}`)}, nil
		}}, nil
	}, nil, nil)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Close()

	if err := mgr.Add(config.Server{Name: "added", Protocol: "stdio", Command: "echo", LazyLoad: boolPtr(true)}); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if st, ok := mgr.State("added"); !ok || st != StateStopped {
		t.Fatalf("state after Add = (%q, %v), want (%q, true)", st, ok, StateStopped)
	}
	caps, err := mgr.Probe(context.Background(), "added")
	if err != nil {
		t.Fatalf("Probe added server: %v", err)
	}
	if len(caps.Tools) != 1 {
		t.Fatalf("Probe tools = %+v, want 1 tool", caps.Tools)
	}
	if _, err := mgr.Call(context.Background(), "added", mcp.Request{JSONRPC: mcp.JSONRPCVersion, ID: json.RawMessage("1"), Method: "tools/call"}); err != nil {
		t.Fatalf("Call added server: %v", err)
	}
	if err := mgr.Retire(context.Background(), "added"); err != nil {
		t.Fatalf("Retire added server: %v", err)
	}
	if _, ok := mgr.State("added"); ok {
		t.Fatal("added server still present after Retire")
	}
}

func TestDoubleRetire(t *testing.T) {
	tests := []struct {
		name       string
		concurrent bool
	}{
		{name: "sequential"},
		{name: "concurrent", concurrent: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var closes atomic.Int32
			cfg := testConfig(config.Server{Name: "srv", Protocol: "stdio", Command: "echo", LazyLoad: boolPtr(true)})
			mgr, err := NewManager(cfg, func(config.Server) (Client, error) {
				return &fakeClient{closeFn: func() error { closes.Add(1); return nil }}, nil
			}, nil, nil)
			if err != nil {
				t.Fatalf("NewManager: %v", err)
			}
			defer mgr.Close()

			if _, err := mgr.Call(context.Background(), "srv", mcp.Request{JSONRPC: mcp.JSONRPCVersion, ID: json.RawMessage("1"), Method: "ping"}); err != nil {
				t.Fatalf("Call: %v", err)
			}

			if tc.concurrent {
				start := make(chan struct{})
				errs := make([]error, 2)
				var wg sync.WaitGroup
				for i := range errs {
					wg.Add(1)
					go func(i int) {
						defer wg.Done()
						<-start
						errs[i] = mgr.Retire(context.Background(), "srv")
					}(i)
				}
				close(start)
				done := make(chan struct{})
				go func() { wg.Wait(); close(done) }()
				select {
				case <-done:
				case <-time.After(2 * time.Second):
					t.Fatal("concurrent Retire calls did not finish")
				}
			} else {
				if err := mgr.Retire(context.Background(), "srv"); err != nil {
					t.Fatalf("first Retire: %v", err)
				}
				if err := mgr.Retire(context.Background(), "srv"); err == nil {
					t.Fatal("second Retire of unknown server returned nil")
				}
			}

			if got := closes.Load(); got != 1 {
				t.Fatalf("closes after double Retire = %d, want 1", got)
			}
			if _, ok := mgr.State("srv"); ok {
				t.Fatal("server still present after Retire")
			}
		})
	}
}

func TestConcurrentReconciliation(t *testing.T) {
	tests := []struct {
		name string
		ops  int
	}{
		{name: "moderate contention", ops: 40},
		{name: "high contention", ops: 100},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := testConfig(
				config.Server{Name: "a", Protocol: "stdio", Command: "echo", LazyLoad: boolPtr(true)},
				config.Server{Name: "b", Protocol: "http", URL: "http://localhost:1", LazyLoad: boolPtr(false)},
			)
			mgr, err := NewManager(cfg, func(config.Server) (Client, error) { return &fakeClient{}, nil }, nil, nil)
			if err != nil {
				t.Fatalf("NewManager: %v", err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			mgr.Start(ctx)

			var added atomic.Int32
			var wg sync.WaitGroup
			run := func(fn func()) {
				wg.Add(1)
				go func() {
					defer wg.Done()
					fn()
				}()
			}
			req := mcp.Request{JSONRPC: mcp.JSONRPCVersion, ID: json.RawMessage("1"), Method: "ping"}

			for i := 0; i < 2; i++ {
				run(func() {
					for j := 0; j < tc.ops; j++ {
						_, _ = mgr.Call(ctx, "a", req)
						_ = mgr.CallStream(ctx, "b", req, func(json.RawMessage) error { return nil })
						_ = mgr.Notify(ctx, "a", mcp.Notification{JSONRPC: mcp.JSONRPCVersion, Method: "ping"})
					}
				})
			}
			for i := 0; i < 2; i++ {
				run(func() {
					for j := 0; j < tc.ops; j++ {
						_, _ = mgr.Probe(ctx, "a")
						_, _ = mgr.Probe(ctx, "b")
					}
				})
			}
			run(func() {
				for j := 0; j < tc.ops; j++ {
					mgr.State("a")
					mgr.State("b")
					mgr.State("missing")
				}
			})
			run(func() {
				for j := 0; j < tc.ops; j++ {
					name := fmt.Sprintf("dyn-%d", added.Add(1))
					if err := mgr.Add(config.Server{Name: name, Protocol: "stdio", Command: "echo", LazyLoad: boolPtr(true)}); err != nil {
						t.Errorf("Add %s: %v", name, err)
						continue
					}
					_, _ = mgr.Call(ctx, name, req)
				}
			})
			run(func() {
				for j := 0; j < tc.ops; j++ {
					_ = mgr.Retire(ctx, "a")
					if j%5 == 0 {
						_ = mgr.Retire(ctx, "b")
					}
				}
			})

			done := make(chan struct{})
			go func() { wg.Wait(); close(done) }()
			select {
			case <-done:
			case <-ctx.Done():
				t.Fatal("concurrent reconciliation operations did not finish")
			}
			if err := mgr.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
		})
	}
}
