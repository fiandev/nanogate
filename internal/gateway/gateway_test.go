package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fiandev/nanogate/internal/child"
	"github.com/fiandev/nanogate/internal/config"
	"github.com/fiandev/nanogate/internal/mcp"
	"github.com/fiandev/nanogate/internal/observability"
	"github.com/fiandev/nanogate/internal/registry"
	"github.com/fiandev/nanogate/internal/reload"
	"github.com/fiandev/nanogate/internal/router"
	"github.com/fiandev/nanogate/internal/transport/northbound"
)

type fakeClient struct {
	startErr error
}

func (f *fakeClient) Start(context.Context) error { return f.startErr }

func (f *fakeClient) Call(_ context.Context, req mcp.Request) (mcp.Response, error) {
	var result any
	switch req.Method {
	case "tools/list":
		result = mcp.ListToolsResult{Tools: []mcp.Tool{{Name: "t1"}, {Name: "t2"}}}
	case "resources/list":
		result = mcp.ListResourcesResult{Resources: []mcp.Resource{{URI: "file:///a", Name: "a"}}}
	case "prompts/list":
		result = mcp.ListPromptsResult{}
	default:
		result = map[string]any{}
	}
	raw, _ := json.Marshal(result)
	return mcp.Response{JSONRPC: mcp.JSONRPCVersion, ID: req.ID, Result: raw}, nil
}

func (f *fakeClient) CallStream(context.Context, mcp.Request, func(json.RawMessage) error) error {
	return nil
}

func (f *fakeClient) Notify(context.Context, mcp.Notification) error { return nil }
func (f *fakeClient) Close() error                                   { return nil }

type fakeRunner struct {
	onRun func()
}

func (r *fakeRunner) Run(context.Context) error {
	if r.onRun != nil {
		r.onRun()
	}
	return nil
}

func TestSetOnReady(t *testing.T) {
	cfg := &config.Config{
		Gateway: config.Gateway{
			Protocol:     "stdio",
			Optimization: config.Optimization{IdleTimeoutSeconds: 60},
		},
		MCPServers: []config.Server{
			{Name: "alpha", Protocol: "stdio"},
			{Name: "beta", Protocol: "http", URL: "http://localhost:9999"},
		},
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	metrics := observability.NewMetrics()
	probeErr := errors.New("dial failed")

	mgr, err := child.NewManager(cfg, func(s config.Server) (child.Client, error) {
		if s.Name == "beta" {
			return &fakeClient{startErr: probeErr}, nil
		}
		return &fakeClient{}, nil
	}, metrics, logger)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	reg := registry.New()
	var events []string
	var got []ServerStatus

	gw := &Gateway{
		cfg:      cfg,
		logger:   logger,
		metrics:  metrics,
		manager:  mgr,
		registry: reg,
		router:   router.New(reg, mgr, metrics),
		northbound: &fakeRunner{
			onRun: func() { events = append(events, "northbound") },
		},
	}
	gw.SetOnReady(func(statuses []ServerStatus) {
		events = append(events, "ready")
		got = statuses
	})

	if err := gw.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if len(events) != 2 || events[0] != "ready" || events[1] != "northbound" {
		t.Fatalf("unexpected event order: %v", events)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 statuses, got %d", len(got))
	}
	if got[0].Name != "alpha" || got[0].Protocol != "stdio" || !got[0].Ready || got[0].Tools != 2 || got[0].Resources != 1 || got[0].Prompts != 0 || got[0].Err != nil {
		t.Fatalf("unexpected status[0]: %+v", got[0])
	}
	if got[1].Name != "beta" || got[1].Protocol != "http" || got[1].Ready || !errors.Is(got[1].Err, probeErr) {
		t.Fatalf("unexpected status[1]: %+v", got[1])
	}
}

// --- reload test helpers ---------------------------------------------------

func boolPtr(b bool) *bool { return &b }

func baseConfig(servers ...config.Server) *config.Config {
	return &config.Config{
		Gateway: config.Gateway{
			Protocol:     "stdio",
			Optimization: config.Optimization{IdleTimeoutSeconds: 60},
		},
		MCPServers: servers,
	}
}

func testServer(name, id string) config.Server {
	return config.Server{Name: name, Protocol: "stdio", Command: id}
}

func serverID(s config.Server) string {
	if s.Command != "" {
		return s.Command
	}
	return s.URL
}

// testCaps derives capabilities from a fake command/URL so tests can predict
// exposed names without hard-coding large capability structs.
func testCaps(s config.Server) mcp.Capabilities {
	id := serverID(s)
	if id == "" {
		return mcp.Capabilities{}
	}
	caps := mcp.Capabilities{
		Tools:     []mcp.Tool{{Name: id + "-tool"}},
		Resources: []mcp.Resource{{URI: "res://" + id, Name: id}},
		Prompts:   []mcp.Prompt{{Name: id + "-prompt"}},
	}
	switch id {
	case "tools-only":
		caps.Resources, caps.Prompts = nil, nil
	case "resources-only":
		caps.Tools, caps.Prompts = nil, nil
	case "prompts-only":
		caps.Tools, caps.Resources = nil, nil
	}
	return caps
}

type reloadClient struct {
	caps        mcp.Capabilities
	failList    bool
	blockCall   <-chan struct{}
	callStarted chan struct{}
	startFn     func(context.Context) error
	closeErr    error

	starts atomic.Int32
	closes atomic.Int32
	once   sync.Once
}

func (c *reloadClient) Start(ctx context.Context) error {
	c.starts.Add(1)
	if c.startFn != nil {
		return c.startFn(ctx)
	}
	return nil
}

func (c *reloadClient) Call(ctx context.Context, req mcp.Request) (mcp.Response, error) {
	if c.failList && strings.HasSuffix(req.Method, "/list") {
		return mcp.Response{}, errors.New("probe failed")
	}
	if c.blockCall != nil && req.Method == "tools/call" {
		if c.callStarted != nil {
			c.once.Do(func() { close(c.callStarted) })
		}
		select {
		case <-c.blockCall:
		case <-ctx.Done():
			return mcp.Response{}, ctx.Err()
		}
	}
	var result any
	switch req.Method {
	case "tools/list":
		result = mcp.ListToolsResult{Tools: c.caps.Tools}
	case "resources/list":
		result = mcp.ListResourcesResult{Resources: c.caps.Resources}
	case "prompts/list":
		result = mcp.ListPromptsResult{Prompts: c.caps.Prompts}
	default:
		result = map[string]any{}
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return mcp.Response{}, err
	}
	return mcp.Response{JSONRPC: mcp.JSONRPCVersion, ID: req.ID, Result: raw}, nil
}

func (c *reloadClient) CallStream(context.Context, mcp.Request, func(json.RawMessage) error) error {
	return nil
}
func (c *reloadClient) Notify(context.Context, mcp.Notification) error { return nil }
func (c *reloadClient) Close() error {
	c.closes.Add(1)
	return c.closeErr
}

type reloadEnv struct {
	gw     *Gateway
	logBuf *bytes.Buffer

	mu          sync.Mutex
	clients     map[string][]*reloadClient
	blockCall   <-chan struct{}
	callStarted chan struct{}
	startFn     func(config.Server) func(context.Context) error
	closeErrFn  func(config.Server) error
}

func newReloadEnv(t *testing.T, cfg *config.Config) *reloadEnv {
	t.Helper()
	logBuf := &bytes.Buffer{}
	logger := slog.New(slog.NewTextHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	metrics := observability.NewMetrics()
	e := &reloadEnv{logBuf: logBuf, clients: make(map[string][]*reloadClient)}

	factory := func(s config.Server) (child.Client, error) {
		c := &reloadClient{
			caps:        testCaps(s),
			failList:    serverID(s) == "fail",
			blockCall:   e.blockCall,
			callStarted: e.callStarted,
		}
		if e.closeErrFn != nil {
			c.closeErr = e.closeErrFn(s)
		}
		if e.startFn != nil {
			c.startFn = e.startFn(s)
		}
		e.mu.Lock()
		e.clients[s.Name] = append(e.clients[s.Name], c)
		e.mu.Unlock()
		return c, nil
	}
	mgr, err := child.NewManager(cfg, factory, metrics, logger)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	reg := registry.New()
	for _, s := range cfg.MCPServers {
		reg.SetServer(s.Name, s.NamespacePrefix, testCaps(s))
	}
	gw := &Gateway{
		cfg:        cfg,
		logger:     logger,
		metrics:    metrics,
		manager:    mgr,
		registry:   reg,
		router:     router.New(reg, mgr, metrics),
		northbound: &fakeRunner{},
		hub:        northbound.NewHub(logger),
		runCtx:     context.Background(),
	}
	t.Cleanup(func() { _ = mgr.Close() })
	e.gw = gw
	return e
}

func (e *reloadEnv) lastClient(name string) *reloadClient {
	e.mu.Lock()
	defer e.mu.Unlock()
	all := e.clients[name]
	if len(all) == 0 {
		return nil
	}
	return all[len(all)-1]
}

func (e *reloadEnv) clientCount(name string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.clients[name])
}

func (e *reloadEnv) logs() string { return e.logBuf.String() }

func serverNames(servers []config.Server) []string {
	out := make([]string, 0, len(servers))
	for _, s := range servers {
		out = append(out, s.Name)
	}
	return out
}

func toolNamesOf(gw *Gateway) []string {
	tools := gw.Registry().ListTools()
	out := make([]string, 0, len(tools))
	for _, t := range tools {
		out = append(out, t.Name)
	}
	return out
}

func writeYAML(t *testing.T, path string, servers []config.Server) {
	t.Helper()
	var b strings.Builder
	b.WriteString("gateway:\n  protocol: stdio\n  optimization:\n    idle_timeout_seconds: 60\n")
	if len(servers) > 0 {
		b.WriteString("mcp_servers:\n")
		for _, s := range servers {
			fmt.Fprintf(&b, "  - name: %s\n    protocol: stdio\n    command: %s\n", s.Name, s.Command)
		}
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
}

type recordingSession struct {
	mu      sync.Mutex
	methods []string
}

func (s *recordingSession) ID() string { return "recording-session" }
func (s *recordingSession) Notify(n mcp.Notification) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.methods = append(s.methods, n.Method)
	return nil
}
func (s *recordingSession) snapshot() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.methods)
}

type blockingRunner struct {
	started chan struct{}
	once    sync.Once
}

func (r *blockingRunner) Run(ctx context.Context) error {
	r.once.Do(func() { close(r.started) })
	<-ctx.Done()
	return nil
}

// --- reconciliation table --------------------------------------------------

func TestApplyReloadReconciliation(t *testing.T) {
	alpha := testServer("alpha", "alpha")
	beta := testServer("beta", "beta")

	tests := []struct {
		name                 string
		initial              []config.Server
		next                 []config.Server
		nextGateway          *config.Gateway
		eventErr             error
		wantServers          []string
		wantTools            []string
		wantGone             []string
		wantAdded            int
		wantUpdated          int
		wantRemoved          int
		wantTotal            uint64
		wantFailures         uint64
		wantVersionUnchanged bool
		wantErr              bool
	}{
		{
			name:        "add server",
			initial:     []config.Server{alpha},
			next:        []config.Server{alpha, beta},
			wantServers: []string{"alpha", "beta"},
			wantTools:   []string{"alpha-tool", "beta-tool"},
			wantAdded:   1,
			wantTotal:   1,
		},
		{
			name:        "remove server",
			initial:     []config.Server{alpha, beta},
			next:        []config.Server{alpha},
			wantServers: []string{"alpha"},
			wantTools:   []string{"alpha-tool"},
			wantGone:    []string{"beta"},
			wantRemoved: 1,
			wantTotal:   1,
		},
		{
			name:        "update server",
			initial:     []config.Server{alpha, beta},
			next:        []config.Server{alpha, testServer("beta", "beta-v2")},
			wantServers: []string{"alpha", "beta"},
			wantTools:   []string{"alpha-tool", "beta-v2-tool"},
			wantUpdated: 1,
			wantTotal:   1,
		},
		{
			name:                 "no-op",
			initial:              []config.Server{alpha},
			next:                 []config.Server{alpha},
			wantServers:          []string{"alpha"},
			wantTools:            []string{"alpha-tool"},
			wantVersionUnchanged: true,
		},
		{
			name:    "gateway-only change ignored",
			initial: []config.Server{alpha},
			next:    []config.Server{alpha},
			nextGateway: &config.Gateway{
				Protocol:  "http",
				Listen:    ":9999",
				AuthToken: "TOP_SECRET_123",
			},
			wantServers:          []string{"alpha"},
			wantTools:            []string{"alpha-tool"},
			wantVersionUnchanged: true,
		},
		{
			name:                 "invalid event keeps last good",
			initial:              []config.Server{alpha},
			eventErr:             errors.New("bad yaml"),
			wantServers:          []string{"alpha"},
			wantTools:            []string{"alpha-tool"},
			wantFailures:         1,
			wantTotal:            1,
			wantVersionUnchanged: true,
			wantErr:              true,
		},
		{
			name:        "namespace prefix change",
			initial:     []config.Server{alpha},
			next:        []config.Server{{Name: "alpha", Protocol: "stdio", Command: "alpha", NamespacePrefix: "pfx"}},
			wantServers: []string{"alpha"},
			wantTools:   []string{"pfx_alpha-tool"},
			wantUpdated: 1,
			wantTotal:   1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := baseConfig(tc.initial...)
			env := newReloadEnv(t, cfg)
			beforeVersion := env.gw.Registry().Version()
			beforeCfg := env.gw.cfg

			ev := reload.Event{Version: 7}
			if tc.eventErr != nil {
				ev.Err = tc.eventErr
			} else {
				gwCfg := cfg.Gateway
				if tc.nextGateway != nil {
					gwCfg = *tc.nextGateway
				}
				ev.Config = &config.Config{Gateway: gwCfg, MCPServers: tc.next}
			}

			err := env.gw.applyReload(context.Background(), ev)
			if (err != nil) != tc.wantErr {
				t.Fatalf("applyReload error = %v, wantErr %v", err, tc.wantErr)
			}
			if got := serverNames(env.gw.cfg.MCPServers); !slices.Equal(got, tc.wantServers) {
				t.Fatalf("config servers = %v, want %v", got, tc.wantServers)
			}
			if got := toolNamesOf(env.gw); !slices.Equal(got, tc.wantTools) {
				t.Fatalf("exposed tools = %v, want %v", got, tc.wantTools)
			}
			for _, name := range tc.wantGone {
				if _, ok := env.gw.Manager().State(name); ok {
					t.Fatalf("server %s still managed after removal", name)
				}
				if c := env.lastClient(name); c != nil && c.closes.Load() == 0 {
					t.Fatalf("removed server %s client was not closed", name)
				}
			}
			if tc.wantVersionUnchanged && env.gw.Registry().Version() != beforeVersion {
				t.Fatalf("registry version changed on ignored reload: got %d, want %d",
					env.gw.Registry().Version(), beforeVersion)
			}
			if tc.eventErr != nil && env.gw.cfg != beforeCfg {
				t.Fatal("invalid event replaced last-good config")
			}
			stats := env.gw.Metrics().ReloadStats()
			if stats.Total != tc.wantTotal || stats.Failures != tc.wantFailures ||
				stats.Added != uint64(tc.wantAdded) || stats.Updated != uint64(tc.wantUpdated) ||
				stats.Removed != uint64(tc.wantRemoved) {
				t.Fatalf("reload stats = %+v, want total=%d failures=%d added=%d updated=%d removed=%d",
					stats, tc.wantTotal, tc.wantFailures, tc.wantAdded, tc.wantUpdated, tc.wantRemoved)
			}
			if strings.Contains(env.logs(), "TOP_SECRET_123") {
				t.Fatal("gateway-only reload logged a secret value")
			}
			if tc.nextGateway != nil && !strings.Contains(env.logs(), "AuthToken") {
				t.Fatalf("gateway-only reload did not log changed field names: %s", env.logs())
			}
		})
	}
}

func TestApplyReloadBroadcastsOnlyChangedCategories(t *testing.T) {
	const (
		toolsMethod     = "notifications/tools/list_changed"
		resourcesMethod = "notifications/resources/list_changed"
		promptsMethod   = "notifications/prompts/list_changed"
	)

	httpServer := func(lazy bool) config.Server {
		return config.Server{
			Name: "http-srv", Protocol: "http", URL: "http://example.test", LazyLoad: boolPtr(lazy),
		}
	}

	tests := []struct {
		name    string
		initial []config.Server
		next    []config.Server
		want    []string
	}{
		{
			name:    "all categories on add",
			initial: []config.Server{testServer("alpha", "alpha")},
			next:    []config.Server{testServer("alpha", "alpha"), testServer("beta", "beta")},
			want:    []string{toolsMethod, resourcesMethod, promptsMethod},
		},
		{
			name:    "tools only",
			initial: []config.Server{testServer("alpha", "alpha")},
			next:    []config.Server{testServer("alpha", "alpha"), testServer("t", "tools-only")},
			want:    []string{toolsMethod},
		},
		{
			name:    "resources only",
			initial: []config.Server{testServer("alpha", "alpha")},
			next:    []config.Server{testServer("alpha", "alpha"), testServer("r", "resources-only")},
			want:    []string{resourcesMethod},
		},
		{
			name:    "prompts only",
			initial: []config.Server{testServer("alpha", "alpha")},
			next:    []config.Server{testServer("alpha", "alpha"), testServer("p", "prompts-only")},
			want:    []string{promptsMethod},
		},
		{
			name:    "remove withdraws all categories",
			initial: []config.Server{testServer("alpha", "alpha"), testServer("beta", "beta")},
			next:    []config.Server{testServer("alpha", "alpha")},
			want:    []string{toolsMethod, resourcesMethod, promptsMethod},
		},
		{
			name:    "same exposed names means no notification",
			initial: []config.Server{httpServer(true)},
			next:    []config.Server{httpServer(false)},
			want:    nil,
		},
		{
			name:    "namespace prefix changes exposed names",
			initial: []config.Server{testServer("alpha", "alpha")},
			next:    []config.Server{{Name: "alpha", Protocol: "stdio", Command: "alpha", NamespacePrefix: "pfx"}},
			want:    []string{toolsMethod, resourcesMethod, promptsMethod},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := newReloadEnv(t, baseConfig(tc.initial...))
			sess := &recordingSession{}
			unregister := env.gw.Notifier().Register(sess)
			defer unregister()

			err := env.gw.applyReload(context.Background(), reload.Event{
				Version: 1,
				Config:  baseConfig(tc.next...),
			})
			if err != nil {
				t.Fatalf("applyReload: %v", err)
			}
			got := sess.snapshot()
			slices.Sort(got)
			want := slices.Clone(tc.want)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Fatalf("notifications = %v, want %v", got, want)
			}
		})
	}
}

func TestApplyReloadProbeFailureRollback(t *testing.T) {
	alpha := testServer("alpha", "alpha")
	beta := testServer("beta", "beta-v1")

	tests := []struct {
		name       string
		next       []config.Server
		wantBetaID string
		wantGone   bool
	}{
		{
			name:       "updated server keeps last good definition and caps",
			next:       []config.Server{alpha, testServer("beta", "fail")},
			wantBetaID: "beta-v1",
		},
		{
			name:     "added failing server is not published",
			next:     []config.Server{alpha, beta, testServer("gamma", "fail")},
			wantGone: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := newReloadEnv(t, baseConfig(alpha, beta))
			err := env.gw.applyReload(context.Background(), reload.Event{
				Version: 2,
				Config:  baseConfig(tc.next...),
			})
			if err == nil || !strings.Contains(err.Error(), "probe server") {
				t.Fatalf("applyReload error = %v, want probe failure", err)
			}

			tools := toolNamesOf(env.gw)
			if tc.wantGone {
				if slices.Contains(tools, "fail-tool") {
					t.Fatalf("failed added server leaked into registry: %v", tools)
				}
				for _, s := range env.gw.cfg.MCPServers {
					if s.Name == "gamma" {
						t.Fatal("failed added server leaked into config")
					}
				}
				if _, ok := env.gw.Manager().State("gamma"); ok {
					t.Fatal("failed added server still managed")
				}
				return
			}

			if !slices.Contains(tools, tc.wantBetaID+"-tool") || slices.Contains(tools, "fail-tool") {
				t.Fatalf("exposed tools after rollback = %v, want %s-tool", tools, tc.wantBetaID)
			}
			for _, s := range env.gw.cfg.MCPServers {
				if s.Name == "beta" && serverID(s) != tc.wantBetaID {
					t.Fatalf("rolled-back config server = %+v, want id %s", s, tc.wantBetaID)
				}
			}
			st, ok := env.gw.Manager().State("beta")
			if !ok || st == child.StateDraining {
				t.Fatalf("rolled-back server state = (%q, %v), want a usable non-draining entry", st, ok)
			}
			if c := env.lastClient("beta"); c == nil || c.closes.Load() == 0 {
				t.Fatal("failed probe client was not closed")
			}
			// The rolled-back definition must actually be callable again.
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			if _, err := env.gw.Manager().Call(ctx, "beta", mcp.Request{
				JSONRPC: mcp.JSONRPCVersion, ID: json.RawMessage("1"), Method: "tools/list",
			}); err != nil {
				t.Fatalf("call to rolled-back server: %v", err)
			}
			if stats := env.gw.Metrics().ReloadStats(); stats.Failures != 1 || stats.Total != 1 || stats.Updated != 0 {
				t.Fatalf("reload stats after rollback = %+v", stats)
			}
		})
	}
}

func TestApplyReloadWaitsForInFlightCallOnRemoval(t *testing.T) {
	blocked := make(chan struct{})
	started := make(chan struct{})
	env := newReloadEnv(t, baseConfig(testServer("slow", "slow")))
	env.blockCall = blocked
	env.callStarted = started

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	callDone := make(chan error, 1)
	go func() {
		_, err := env.gw.Manager().Call(ctx, "slow", mcp.Request{
			JSONRPC: mcp.JSONRPCVersion, ID: json.RawMessage("1"), Method: "tools/call",
		})
		callDone <- err
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight call did not start")
	}

	reloadDone := make(chan error, 1)
	go func() {
		reloadDone <- env.gw.applyReload(ctx, reload.Event{
			Version: 3,
			Config:  baseConfig(),
		})
	}()

	select {
	case err := <-reloadDone:
		t.Fatalf("reload finished before in-flight call completed: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	if st, ok := env.gw.Manager().State("slow"); !ok || st != child.StateDraining {
		t.Fatalf("state during removal = (%q, %v), want draining", st, ok)
	}

	close(blocked)
	select {
	case err := <-callDone:
		if err != nil {
			t.Fatalf("in-flight call: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight call did not finish")
	}
	select {
	case err := <-reloadDone:
		if err != nil {
			t.Fatalf("applyReload: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("reload did not finish after in-flight call")
	}
	if c := env.lastClient("slow"); c == nil || c.closes.Load() != 1 {
		t.Fatalf("slow client closes = %d, want 1", func() int32 {
			if c == nil {
				return -1
			}
			return c.closes.Load()
		}())
	}
}

func TestWatcherStopsOnCancel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nanogate.yaml")
	writeYAML(t, path, nil)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	gw, err := NewWithOptions(baseConfig(), logger,
		WithConfigWatch(path, 10*time.Millisecond, 0),
		WithStdio(bytes.NewReader(nil), io.Discard),
	)
	if err != nil {
		t.Fatalf("NewWithOptions: %v", err)
	}
	runner := &blockingRunner{started: make(chan struct{})}
	gw.northbound = runner

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- gw.Run(ctx) }()

	select {
	case <-runner.started:
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("northbound runner did not start")
	}
	// Give the watcher time to establish its baseline hash before changing
	// the file, otherwise the first poll would treat the new content as the
	// baseline and (correctly) emit nothing.
	time.Sleep(100 * time.Millisecond)

	writeYAML(t, path, []config.Server{testServer("alpha", "alpha")})
	deadline := time.Now().Add(2 * time.Second)
	for gw.Metrics().ReloadStats().Total == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if gw.Metrics().ReloadStats().Total == 0 {
		cancel()
		t.Fatal("watcher did not observe config change")
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after cancel")
	}

	before := gw.Metrics().ReloadStats()
	writeYAML(t, path, []config.Server{testServer("beta", "beta")})
	time.Sleep(150 * time.Millisecond)
	if after := gw.Metrics().ReloadStats(); after != before {
		t.Fatalf("watcher still active after Run returned: before=%+v after=%+v", before, after)
	}
}

func TestReloadNow(t *testing.T) {
	t.Run("without watch path", func(t *testing.T) {
		env := newReloadEnv(t, baseConfig(testServer("alpha", "alpha")))
		err := env.gw.ReloadNow(context.Background())
		if err == nil || !strings.Contains(err.Error(), "watch") {
			t.Fatalf("ReloadNow error = %v, want not-configured error", err)
		}
	})

	t.Run("applies watched file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "nanogate.yaml")
		writeYAML(t, path, []config.Server{testServer("alpha", "alpha"), testServer("beta", "beta")})
		env := newReloadEnv(t, baseConfig(testServer("alpha", "alpha")))
		WithConfigWatch(path, time.Millisecond, 0)(env.gw)

		if err := env.gw.ReloadNow(context.Background()); err != nil {
			t.Fatalf("ReloadNow: %v", err)
		}
		if got := serverNames(env.gw.cfg.MCPServers); !slices.Equal(got, []string{"alpha", "beta"}) {
			t.Fatalf("config servers = %v", got)
		}
		if got := toolNamesOf(env.gw); !slices.Contains(got, "beta-tool") {
			t.Fatalf("exposed tools = %v, want beta-tool", got)
		}
		if stats := env.gw.Metrics().ReloadStats(); stats.Total != 1 || stats.Added != 1 {
			t.Fatalf("reload stats = %+v", stats)
		}
	})

	t.Run("invalid file keeps last good", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "nanogate.yaml")
		if err := os.WriteFile(path, []byte(":\n  - [unclosed\n"), 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}
		env := newReloadEnv(t, baseConfig(testServer("alpha", "alpha")))
		WithConfigWatch(path, time.Millisecond, 0)(env.gw)
		beforeTools := toolNamesOf(env.gw)

		if err := env.gw.ReloadNow(context.Background()); err == nil {
			t.Fatal("ReloadNow accepted invalid config")
		}
		if got := toolNamesOf(env.gw); !slices.Equal(got, beforeTools) {
			t.Fatalf("exposed tools after invalid file = %v, want %v", got, beforeTools)
		}
		if stats := env.gw.Metrics().ReloadStats(); stats.Total != 1 || stats.Failures != 1 {
			t.Fatalf("reload stats = %+v", stats)
		}
	})
}

func TestApplyReloadBoundedStartReleasesReloadMu(t *testing.T) {
	alpha := testServer("alpha", "alpha")
	env := newReloadEnv(t, baseConfig(alpha))
	env.startFn = func(s config.Server) func(context.Context) error {
		if s.Name != "wedged" {
			return nil
		}
		return func(ctx context.Context) error {
			// A child that accepts the connection but never answers initialize:
			// only a canceled/bounded Start context may release it.
			<-ctx.Done()
			return ctx.Err()
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type result struct {
		err     error
		elapsed time.Duration
	}
	done := make(chan result, 1)
	start := time.Now()
	go func() {
		err := env.gw.applyReload(ctx, reload.Event{
			Version: 11,
			Config:  baseConfig(alpha, testServer("wedged", "wedged")),
		})
		done <- result{err: err, elapsed: time.Since(start)}
	}()

	time.Sleep(30 * time.Millisecond) // let the fake Start block
	cancel()
	select {
	case res := <-done:
		if !errors.Is(res.err, context.Canceled) {
			t.Fatalf("applyReload error = %v, want context.Canceled", res.err)
		}
		if res.elapsed > time.Second {
			t.Fatalf("applyReload took %s, want bounded by caller cancellation", res.elapsed)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("applyReload stayed wedged after caller cancellation")
	}

	// A follow-up reload must be able to acquire reloadMu again.
	followDone := make(chan error, 1)
	go func() {
		followDone <- env.gw.applyReload(context.Background(), reload.Event{
			Version: 12,
			Config:  baseConfig(alpha),
		})
	}()
	select {
	case err := <-followDone:
		if err != nil {
			t.Fatalf("follow-up applyReload: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("reloadMu is still held after a wedged probe")
	}
}

func TestApplyReloadRetireFailureKeepsLastGood(t *testing.T) {
	alpha := testServer("alpha", "alpha")
	betaV1 := testServer("beta", "beta-v1")
	betaV2 := testServer("beta", "beta-v2")
	closeErr := errors.New("close failed")

	tests := []struct {
		name         string
		next         []config.Server
		failClose    bool
		cancelRunCtx bool
	}{
		{name: "update close error", next: []config.Server{alpha, betaV2}, failClose: true},
		{name: "remove close error", next: []config.Server{alpha}, failClose: true},
		{name: "update canceled run context", next: []config.Server{alpha, betaV2}, cancelRunCtx: true},
		{name: "remove canceled run context", next: []config.Server{alpha}, cancelRunCtx: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := newReloadEnv(t, baseConfig(alpha, betaV1))
			if tc.failClose {
				env.closeErrFn = func(s config.Server) error {
					if s.Name == "beta" {
						return closeErr
					}
					return nil
				}
			}
			if tc.cancelRunCtx {
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				env.gw.runCtx = ctx
			}

			// Retire must have something to close and an in-flight call to
			// drain; otherwise Close errors and cancel-aborts cannot occur.
			blocked := make(chan struct{})
			started := make(chan struct{})
			env.blockCall = blocked
			env.callStarted = started
			callDone := make(chan error, 1)
			go func() {
				_, callErr := env.gw.Manager().Call(context.Background(), "beta", mcp.Request{
					JSONRPC: mcp.JSONRPCVersion, ID: json.RawMessage("1"), Method: "tools/call",
				})
				callDone <- callErr
			}()
			select {
			case <-started:
			case <-time.After(2 * time.Second):
				t.Fatal("in-flight call did not start")
			}

			event := reload.Event{Version: 5, Config: baseConfig(tc.next...)}
			var err error
			if tc.cancelRunCtx {
				err = env.gw.applyReload(context.Background(), event)
			} else {
				applyDone := make(chan error, 1)
				go func() { applyDone <- env.gw.applyReload(context.Background(), event) }()
				close(blocked) // let the call drain so Retire reaches client.Close
				select {
				case err = <-applyDone:
				case <-time.After(2 * time.Second):
					t.Fatal("applyReload did not finish after drain")
				}
			}
			if tc.cancelRunCtx {
				close(blocked)
			}
			if callErr := <-callDone; callErr != nil {
				t.Fatalf("in-flight call: %v", callErr)
			}
			if err == nil {
				t.Fatal("applyReload succeeded despite failed Retire")
			}
			if tc.failClose && !errors.Is(err, closeErr) {
				t.Fatalf("applyReload error = %v, want close error", err)
			}
			if tc.cancelRunCtx && !errors.Is(err, context.Canceled) {
				t.Fatalf("applyReload error = %v, want context.Canceled", err)
			}

			// Last-good capabilities and definition must survive the failure.
			if tools := toolNamesOf(env.gw); !slices.Contains(tools, "beta-v1-tool") || slices.Contains(tools, "beta-v2-tool") {
				t.Fatalf("exposed tools after failed Retire = %v, want beta-v1-tool", tools)
			}
			if got := serverNames(env.gw.cfg.MCPServers); !slices.Equal(got, []string{"alpha", "beta"}) {
				t.Fatalf("config servers after failed Retire = %v, want [alpha beta]", got)
			}
			for _, s := range env.gw.cfg.MCPServers {
				if s.Name == "beta" && serverID(s) != "beta-v1" {
					t.Fatalf("beta definition after failed Retire = %+v, want beta-v1", s)
				}
			}
			if stats := env.gw.Metrics().ReloadStats(); stats.Total != 1 || stats.Failures != 1 ||
				stats.Added != 0 || stats.Updated != 0 || stats.Removed != 0 {
				t.Fatalf("reload stats after failed Retire = %+v", stats)
			}
			if st, ok := env.gw.Manager().State("beta"); !ok || st == child.StateDraining {
				t.Fatalf("beta state after failed Retire = (%q, %v), want a usable non-draining entry", st, ok)
			}

			// With the fault cleared, the same target config retries cleanly.
			env.closeErrFn = nil
			env.gw.runCtx = context.Background()
			if err := env.gw.applyReload(context.Background(), reload.Event{Version: 6, Config: baseConfig(tc.next...)}); err != nil {
				t.Fatalf("retry applyReload: %v", err)
			}
			if got := serverNames(env.gw.cfg.MCPServers); !slices.Equal(got, serverNames(tc.next)) {
				t.Fatalf("config servers after retry = %v, want %v", got, serverNames(tc.next))
			}
		})
	}
}

func TestReloadNowLoadsUnderReloadMu(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nanogate.yaml")
	writeYAML(t, path, []config.Server{testServer("beta", "beta")})
	env := newReloadEnv(t, baseConfig(testServer("alpha", "alpha")))
	WithConfigWatch(path, time.Millisecond, 0)(env.gw)

	env.gw.reloadMu.Lock()
	done := make(chan error, 1)
	go func() { done <- env.gw.ReloadNow(context.Background()) }()

	// While ReloadNow is blocked on reloadMu, the file changes. It must read
	// the newest snapshot after acquiring the lock, not the stale one.
	time.Sleep(30 * time.Millisecond)
	writeYAML(t, path, []config.Server{testServer("gamma", "gamma")})
	env.gw.reloadMu.Unlock()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ReloadNow: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ReloadNow did not complete")
	}
	if got := serverNames(env.gw.cfg.MCPServers); !slices.Equal(got, []string{"gamma"}) {
		t.Fatalf("config servers = %v, want [gamma] (stale snapshot overwrote newer one)", got)
	}
}

func TestApplyReloadLogsGatewayChangeWithServerChanges(t *testing.T) {
	alpha := testServer("alpha", "alpha")
	env := newReloadEnv(t, baseConfig(alpha))
	next := &config.Config{
		Gateway:    config.Gateway{Protocol: "http", Listen: ":9999", AuthToken: "TOP_SECRET_123"},
		MCPServers: []config.Server{alpha, testServer("beta", "beta")},
	}
	if err := env.gw.applyReload(context.Background(), reload.Event{Version: 13, Config: next}); err != nil {
		t.Fatalf("applyReload: %v", err)
	}
	logs := env.logs()
	if !strings.Contains(logs, "restart required for changed gateway settings") || !strings.Contains(logs, "AuthToken") {
		t.Fatalf("mixed reload did not log the restart requirement: %s", logs)
	}
	if strings.Contains(logs, "TOP_SECRET_123") {
		t.Fatal("mixed reload logged a secret value")
	}
	if env.gw.cfg.Gateway.Protocol != "stdio" {
		t.Fatal("non-reloadable gateway settings were applied")
	}
	if !slices.Contains(toolNamesOf(env.gw), "beta-tool") {
		t.Fatal("server change was not applied in mixed reload")
	}
}

func TestNewWithOptionsContracts(t *testing.T) {
	tests := []struct {
		name     string
		protocol string
		opts     []Option
		wantType any
	}{
		{name: "stdio default", protocol: "stdio", wantType: &northbound.StdioServer{}},
		{name: "http with watch disabled", protocol: "http", opts: []Option{WithoutConfigWatch()}, wantType: &northbound.HTTPServer{}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := baseConfig()
			cfg.Gateway.Protocol = tc.protocol
			cfg.Gateway.Listen = ":0"
			r, w := bytes.NewReader(nil), &bytes.Buffer{}
			opts := append([]Option{WithStdio(r, w)}, tc.opts...)
			gw, err := NewWithOptions(cfg, nil, opts...)
			if err != nil {
				t.Fatalf("NewWithOptions: %v", err)
			}
			if gw.Notifier() == nil || gw.Manager() == nil || gw.Registry() == nil || gw.Metrics() == nil {
				t.Fatal("gateway wiring is incomplete")
			}
			if got, want := fmt.Sprintf("%T", gw.northbound), fmt.Sprintf("%T", tc.wantType); got != want {
				t.Fatalf("northbound type = %s, want %s", got, want)
			}
			if err := gw.ReloadNow(context.Background()); err == nil {
				t.Fatal("watch disabled by default, ReloadNow should fail")
			}
		})
	}

	t.Run("legacy constructors", func(t *testing.T) {
		cfg := baseConfig()
		if _, err := New(cfg, nil); err != nil {
			t.Fatalf("New: %v", err)
		}
		if _, err := NewWithStdio(cfg, nil, bytes.NewReader(nil), io.Discard); err != nil {
			t.Fatalf("NewWithStdio: %v", err)
		}
		if _, err := NewWithOptions(nil, nil); err == nil {
			t.Fatal("nil config must be rejected")
		}
		bad := baseConfig()
		bad.Gateway.Protocol = "bogus"
		if _, err := NewWithOptions(bad, nil); err == nil {
			t.Fatal("unsupported protocol must be rejected")
		}
	})
}
