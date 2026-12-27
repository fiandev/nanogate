package gateway

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fiandev/nanogate/internal/child"
	"github.com/fiandev/nanogate/internal/config"
	"github.com/fiandev/nanogate/internal/mcp"
	"github.com/fiandev/nanogate/internal/observability"
	"github.com/fiandev/nanogate/internal/pool"
	"github.com/fiandev/nanogate/internal/registry"
	"github.com/fiandev/nanogate/internal/reload"
	"github.com/fiandev/nanogate/internal/router"
)

type countingProbeClient struct {
	mu     *sync.Mutex
	counts map[string]int
	name   string
	caps   mcp.Capabilities
	closed *atomic.Int32
}

func (c *countingProbeClient) Start(context.Context) error {
	c.mu.Lock()
	c.counts[c.name]++
	c.mu.Unlock()
	return nil
}

func (c *countingProbeClient) Call(_ context.Context, req mcp.Request) (mcp.Response, error) {
	var result any
	switch req.Method {
	case "tools/list":
		result = mcp.ListToolsResult{Tools: c.caps.Tools}
	case "resources/list":
		result = mcp.ListResourcesResult{Resources: c.caps.Resources}
	case "prompts/list":
		result = mcp.ListPromptsResult{Prompts: c.caps.Prompts}
	case "tools/call":
		result = mcp.CallToolResult{Content: []mcp.Content{{Type: "text", Text: "ok:" + c.name}}}
	default:
		result = map[string]any{}
	}
	raw, _ := json.Marshal(result)
	return mcp.Response{JSONRPC: mcp.JSONRPCVersion, ID: req.ID, Result: raw}, nil
}

func (c *countingProbeClient) CallStream(context.Context, mcp.Request, func(json.RawMessage) error) error {
	return nil
}
func (c *countingProbeClient) Notify(context.Context, mcp.Notification) error { return nil }
func (c *countingProbeClient) Close() error {
	c.closed.Add(1)
	return nil
}

func newToolsStateTestGateway(
	t *testing.T,
	cfg *config.Config,
	cfgPath string,
	counts map[string]int,
	mu *sync.Mutex,
	closes map[string]*atomic.Int32,
	capsByServer map[string]mcp.Capabilities,
) *Gateway {
	t.Helper()
	logger := observability.NewLogger("error")
	metrics := observability.NewMetrics()
	factory := func(srv config.Server) (child.Client, error) {
		mu.Lock()
		cc, ok := closes[srv.Name]
		if !ok {
			cc = &atomic.Int32{}
			closes[srv.Name] = cc
		}
		mu.Unlock()
		return &countingProbeClient{
			mu:     mu,
			counts: counts,
			name:   srv.Name,
			caps:   capsByServer[srv.Name],
			closed: cc,
		}, nil
	}
	mgr, err := child.NewManager(cfg, factory, metrics, logger)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	bal, err := pool.NewBalancer(cfg, mgr, logger)
	if err != nil {
		t.Fatalf("NewBalancer: %v", err)
	}
	reg := registry.New()
	rtr := router.New(reg, bal, metrics)
	return &Gateway{
		cfg:        cfg,
		configPath: cfgPath,
		logger:     logger,
		metrics:    metrics,
		manager:    mgr,
		balancer:   bal,
		registry:   reg,
		router:     rtr,
		northbound: &fakeRunner{},
	}
}

func TestGatewayToolsStateColdAndWarmStart(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "nanogate.yaml")
	statePath := registry.DefaultToolsStatePath(cfgPath)

	eagerFalse := false
	cfg := &config.Config{
		Gateway: config.Gateway{
			Protocol:     "stdio",
			Optimization: config.Optimization{IdleTimeoutSeconds: 60},
		},
		MCPServers: []config.Server{
			{Name: "browser", Protocol: "stdio", Command: "npx", Args: []string{"-y", "@playwright/mcp"}},
			{Name: "eager", Protocol: "stdio", Command: "echo", LazyLoad: &eagerFalse},
		},
	}
	capsByServer := map[string]mcp.Capabilities{
		"browser": {Tools: []mcp.Tool{{Name: "navigate", InputSchema: json.RawMessage(`{}`)}}},
		"eager":   {Tools: []mcp.Tool{{Name: "ping", InputSchema: json.RawMessage(`{}`)}}},
	}

	var mu sync.Mutex
	counts := map[string]int{}
	closes := map[string]*atomic.Int32{}

	// 1. Cold start: no tools state yet -> probes once, saves state, closes immediately.
	gw1 := newToolsStateTestGateway(t, cfg, cfgPath, counts, &mu, closes, capsByServer)
	var ready1 []ServerStatus
	gw1.SetOnReady(func(s []ServerStatus) {
		ready1 = s
		mu.Lock()
		defer mu.Unlock()
		if counts["browser"] != 1 || counts["eager"] != 1 {
			t.Errorf("cold start onReady spawn counts = %v, want browser=1 eager=1", counts)
		}
		if closes["browser"].Load() != 1 || closes["eager"].Load() != 1 {
			t.Errorf("expected both subprocesses closed immediately after probe: browser=%d eager=%d",
				closes["browser"].Load(), closes["eager"].Load())
		}
	})
	if err := gw1.Run(context.Background()); err != nil {
		t.Fatalf("gw1.Run: %v", err)
	}
	// After manager.Start(), lazy browser stays at 1 while explicit lazy_load:false eager starts (2).
	if counts["browser"] != 1 || counts["eager"] != 2 {
		t.Fatalf("cold start final spawn counts = %v, want browser=1 eager=2", counts)
	}
	if _, err := os.Stat(statePath); err != nil {
		t.Fatalf("expected tools state saved at %s: %v", statePath, err)
	}
	for _, st := range ready1 {
		if !st.Ready || st.Cached {
			t.Fatalf("expected cold start status ready=true cached=false, got %+v", st)
		}
	}

	// 2. Warm start: browser stays at 0 spawns! (eager was explicitly lazy_load:false,
	//    so its tools still load from cache without probing, only Start() wakes eager).
	counts2 := map[string]int{}
	closes2 := map[string]*atomic.Int32{}
	gw2 := newToolsStateTestGateway(t, cfg, cfgPath, counts2, &mu, closes2, capsByServer)
	var ready2 []ServerStatus
	gw2.SetOnReady(func(s []ServerStatus) {
		ready2 = s
		mu.Lock()
		defer mu.Unlock()
		// At onReady time (before manager.Start), NEITHER server has spawned!
		if counts2["browser"] != 0 || counts2["eager"] != 0 {
			t.Errorf("warm start spawned servers before ready: %v", counts2)
		}
	})
	if err := gw2.Run(context.Background()); err != nil {
		t.Fatalf("gw2.Run: %v", err)
	}
	for _, st := range ready2 {
		if !st.Ready || !st.Cached {
			t.Fatalf("expected warm start status ready=true cached=true, got %+v", st)
		}
	}
	if counts2["browser"] != 0 || counts2["eager"] != 1 {
		t.Fatalf("warm start final spawn counts = %v, want browser=0 eager=1", counts2)
	}
	if got := gw2.Registry().ListTools(); len(got) != 2 {
		t.Fatalf("expected 2 cached tools on warm start, got %+v", got)
	}
}

func TestGatewayRefreshToolsForceClosesAndPreservesOtherServers(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "nanogate.yaml")
	eagerFalse := false
	cfg := &config.Config{
		Gateway: config.Gateway{
			Protocol:     "stdio",
			Optimization: config.Optimization{IdleTimeoutSeconds: 60},
		},
		MCPServers: []config.Server{
			{Name: "alpha", Protocol: "stdio", Command: "alpha-bin", LazyLoad: &eagerFalse},
			{Name: "beta", Protocol: "stdio", Command: "beta-bin"},
		},
	}
	capsByServer := map[string]mcp.Capabilities{
		"alpha": {Tools: []mcp.Tool{{Name: "a_tool", InputSchema: json.RawMessage(`{}`)}}},
		"beta":  {Tools: []mcp.Tool{{Name: "b_tool", InputSchema: json.RawMessage(`{}`)}}},
	}

	var mu sync.Mutex
	counts := map[string]int{}
	closes := map[string]*atomic.Int32{}
	gw := newToolsStateTestGateway(t, cfg, cfgPath, counts, &mu, closes, capsByServer)
	defer gw.Manager().Close()

	// Full refresh fetches both and immediately stops both (even alpha with lazy_load:false).
	statuses, err := gw.RefreshTools(context.Background(), RefreshOptions{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("RefreshTools all: %v", err)
	}
	if len(statuses) != 2 {
		t.Fatalf("len(statuses) = %d, want 2", len(statuses))
	}
	for _, name := range []string{"alpha", "beta"} {
		if st, _ := gw.Manager().State(name); st != child.StateStopped {
			t.Fatalf("server %s state after RefreshTools = %q, want stopped", name, st)
		}
		if closes[name].Load() != 1 {
			t.Fatalf("server %s closes = %d, want 1", name, closes[name].Load())
		}
	}

	// Single-server refresh updates beta without touching alpha.
	capsByServer["beta"] = mcp.Capabilities{
		Tools: []mcp.Tool{
			{Name: "b_tool", InputSchema: json.RawMessage(`{}`)},
			{Name: "b_tool_v2", InputSchema: json.RawMessage(`{}`)},
		},
	}
	statuses, err = gw.RefreshTools(context.Background(), RefreshOptions{Server: "beta", Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("RefreshTools beta: %v", err)
	}
	if len(statuses) != 1 || statuses[0].Name != "beta" || statuses[0].Tools != 2 {
		t.Fatalf("unexpected single refresh statuses: %+v", statuses)
	}
	if counts["alpha"] != 1 || counts["beta"] != 2 {
		t.Fatalf("unexpected spawn counts after single refresh: %v", counts)
	}

	st, err := registry.LoadToolsState(gw.ToolsStatePath())
	if err != nil {
		t.Fatalf("LoadToolsState: %v", err)
	}
	if _, ok := st.Get(cfg.MCPServers[0]); !ok {
		t.Fatal("expected alpha entry preserved after single-server refresh")
	}
	bCaps, ok := st.Get(cfg.MCPServers[1])
	if !ok || len(bCaps.Tools) != 2 {
		t.Fatalf("expected beta updated to 2 tools, got ok=%v caps=%+v", ok, bCaps)
	}

	// Reload removal also removes server from tools state.
	nextCfg := &config.Config{
		Gateway:    cfg.Gateway,
		MCPServers: []config.Server{cfg.MCPServers[0]},
	}
	if err := gw.applyReload(context.Background(), reload.Event{Path: cfgPath, Config: nextCfg}); err != nil {
		t.Fatalf("applyReload remove beta: %v", err)
	}
	st, err = registry.LoadToolsState(gw.ToolsStatePath())
	if err != nil {
		t.Fatalf("LoadToolsState after reload: %v", err)
	}
	if _, exists := st.Servers["beta"]; exists {
		t.Fatal("expected beta removed from tools state after reload")
	}
}

func TestGatewayCorruptStateSelfHeals(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "nanogate.yaml")
	statePath := registry.DefaultToolsStatePath(cfgPath)
	if err := os.WriteFile(statePath, []byte("{{broken"), 0o600); err != nil {
		t.Fatalf("write corrupt state: %v", err)
	}

	cfg := &config.Config{
		Gateway: config.Gateway{
			Protocol:     "stdio",
			Optimization: config.Optimization{IdleTimeoutSeconds: 60},
		},
		MCPServers: []config.Server{
			{Name: "alpha", Protocol: "stdio", Command: "alpha-bin"},
		},
	}
	capsByServer := map[string]mcp.Capabilities{
		"alpha": {Tools: []mcp.Tool{{Name: "hello", InputSchema: json.RawMessage(`{}`)}}},
	}

	var mu sync.Mutex
	counts := map[string]int{}
	closes := map[string]*atomic.Int32{}
	gw := newToolsStateTestGateway(t, cfg, cfgPath, counts, &mu, closes, capsByServer)
	if err := gw.Run(context.Background()); err != nil {
		t.Fatalf("gw.Run: %v", err)
	}
	if counts["alpha"] != 1 {
		t.Fatalf("expected alpha probed once on corrupt state, got %d", counts["alpha"])
	}
	st, err := registry.LoadToolsState(statePath)
	if err != nil {
		t.Fatalf("expected self-healed state to be valid JSON: %v", err)
	}
	if caps, ok := st.Get(cfg.MCPServers[0]); !ok || len(caps.Tools) != 1 {
		t.Fatalf("expected alpha saved after self-heal, got ok=%v caps=%+v", ok, caps)
	}
}

type barrierProbeClient struct {
	name      string
	active    *atomic.Int32
	maxActive *atomic.Int32
	started   chan struct{}
	release   <-chan struct{}
}

func (c *barrierProbeClient) Start(ctx context.Context) error {
	cur := c.active.Add(1)
	for {
		prev := c.maxActive.Load()
		if cur <= prev || c.maxActive.CompareAndSwap(prev, cur) {
			break
		}
	}
	defer c.active.Add(-1)

	select {
	case c.started <- struct{}{}:
	default:
	}
	select {
	case <-c.release:
	case <-ctx.Done():
		return ctx.Err()
	}
	return nil
}

func (c *barrierProbeClient) Call(_ context.Context, req mcp.Request) (mcp.Response, error) {
	var result any
	switch req.Method {
	case "tools/list":
		result = mcp.ListToolsResult{Tools: []mcp.Tool{{Name: c.name + "_tool", InputSchema: json.RawMessage(`{}`)}}}
	case "resources/list":
		result = mcp.ListResourcesResult{}
	case "prompts/list":
		result = mcp.ListPromptsResult{}
	default:
		result = map[string]any{}
	}
	raw, _ := json.Marshal(result)
	return mcp.Response{JSONRPC: mcp.JSONRPCVersion, ID: req.ID, Result: raw}, nil
}

func (c *barrierProbeClient) CallStream(context.Context, mcp.Request, func(json.RawMessage) error) error {
	return nil
}
func (c *barrierProbeClient) Notify(context.Context, mcp.Notification) error { return nil }
func (c *barrierProbeClient) Close() error                                   { return nil }

func TestGatewayRefreshToolsRunsConcurrently(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "nanogate.yaml")
	cfg := &config.Config{
		Gateway: config.Gateway{
			Protocol:     "stdio",
			Optimization: config.Optimization{IdleTimeoutSeconds: 60},
		},
		MCPServers: []config.Server{
			{Name: "s1", Protocol: "stdio", Command: "cmd1"},
			{Name: "s2", Protocol: "stdio", Command: "cmd2"},
			{Name: "s3", Protocol: "stdio", Command: "cmd3"},
			{Name: "s4", Protocol: "stdio", Command: "cmd4"},
		},
	}

	var active, maxActive atomic.Int32
	started := make(chan struct{}, len(cfg.MCPServers))
	release := make(chan struct{})

	logger := observability.NewLogger("error")
	metrics := observability.NewMetrics()
	mgr, err := child.NewManager(cfg, func(srv config.Server) (child.Client, error) {
		return &barrierProbeClient{
			name:      srv.Name,
			active:    &active,
			maxActive: &maxActive,
			started:   started,
			release:   release,
		}, nil
	}, metrics, logger)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	bal, err := pool.NewBalancer(cfg, mgr, logger)
	if err != nil {
		t.Fatalf("NewBalancer: %v", err)
	}
	reg := registry.New()
	gw := &Gateway{
		cfg:        cfg,
		configPath: cfgPath,
		logger:     logger,
		metrics:    metrics,
		manager:    mgr,
		balancer:   bal,
		registry:   reg,
		router:     router.New(reg, bal, metrics),
		northbound: &fakeRunner{},
	}
	defer gw.Manager().Close()

	done := make(chan error, 1)
	go func() {
		_, err := gw.RefreshTools(context.Background(), RefreshOptions{
			Timeout:     5 * time.Second,
			Concurrency: 2,
		})
		done <- err
	}()

	// Two workers must enter Start concurrently before release is closed.
	for i := 0; i < 2; i++ {
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			close(release)
			t.Fatalf("expected 2 concurrent probes to start (got %d)", i)
		}
	}
	close(release)

	if err := <-done; err != nil {
		t.Fatalf("RefreshTools: %v", err)
	}
	if got := maxActive.Load(); got != 2 {
		t.Fatalf("max concurrent probes = %d, want 2", got)
	}
	if got := len(gw.Registry().ListTools()); got != 4 {
		t.Fatalf("registered tools = %d, want 4", got)
	}
}

func TestGatewayStartupWithoutStateAndReloadForceClose(t *testing.T) {
	eagerFalse := false
	cfg := &config.Config{
		Gateway: config.Gateway{
			Protocol:     "stdio",
			Optimization: config.Optimization{IdleTimeoutSeconds: 60},
		},
		MCPServers: []config.Server{
			{Name: "alpha", Protocol: "stdio", Command: "alpha-bin", LazyLoad: &eagerFalse},
		},
	}
	capsByServer := map[string]mcp.Capabilities{
		"alpha": {Tools: []mcp.Tool{{Name: "a_tool", InputSchema: json.RawMessage(`{}`)}}},
		"beta":  {Tools: []mcp.Tool{{Name: "b_tool", InputSchema: json.RawMessage(`{}`)}}},
	}

	var mu sync.Mutex
	counts := map[string]int{}
	closes := map[string]*atomic.Int32{}
	// Empty configPath disables on-disk tools state persistence.
	gw := newToolsStateTestGateway(t, cfg, "", counts, &mu, closes, capsByServer)

	gw.SetOnReady(func([]ServerStatus) {
		mu.Lock()
		defer mu.Unlock()
		if closes["alpha"].Load() != 1 {
			t.Errorf("expected alpha closed immediately after startup probe without state file, closes=%d", closes["alpha"].Load())
		}
		if st, _ := gw.Manager().State("alpha"); st != child.StateStopped {
			t.Errorf("expected alpha state stopped after startup probe, got %q", st)
		}
	})
	if err := gw.Run(context.Background()); err != nil {
		t.Fatalf("gw.Run: %v", err)
	}

	// On hot-reload, adding a server with lazy_load:false must also force-close after probe.
	gwReload := newToolsStateTestGateway(t, cfg, "", counts, &mu, closes, capsByServer)
	defer gwReload.Manager().Close()
	nextCfg := &config.Config{
		Gateway: cfg.Gateway,
		MCPServers: []config.Server{
			cfg.MCPServers[0],
			{Name: "beta", Protocol: "stdio", Command: "beta-bin", LazyLoad: &eagerFalse},
		},
	}
	if err := gwReload.applyReload(context.Background(), reload.Event{Path: "nanogate.yaml", Config: nextCfg}); err != nil {
		t.Fatalf("applyReload add beta: %v", err)
	}
	if st, _ := gwReload.Manager().State("beta"); st != child.StateStopped {
		t.Fatalf("expected beta state stopped after reload probe, got %q", st)
	}
	if closes["beta"].Load() != 1 {
		t.Fatalf("expected beta closed immediately after reload probe, closes=%d", closes["beta"].Load())
	}
}

func TestGatewayExistingStateSkipsAllStartupProbesUntilReloadOrRefresh(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "nanogate.yaml")
	statePath := registry.DefaultToolsStatePath(cfgPath)

	// Seed state file with old config for alpha (no beta yet).
	oldAlpha := config.Server{Name: "alpha", Protocol: "stdio", Command: "old-alpha-bin"}
	st := registry.NewToolsState()
	st.Set(oldAlpha, mcp.Capabilities{
		Tools: []mcp.Tool{{Name: "cached_tool", InputSchema: json.RawMessage(`{}`)}},
	}, time.Now())
	if err := registry.SaveToolsState(statePath, st); err != nil {
		t.Fatalf("SaveToolsState: %v", err)
	}

	// Config now has modified alpha (different command/hash) and a brand new beta.
	cfg := &config.Config{
		Gateway: config.Gateway{
			Protocol:     "stdio",
			Optimization: config.Optimization{IdleTimeoutSeconds: 60},
		},
		MCPServers: []config.Server{
			{Name: "alpha", Protocol: "stdio", Command: "new-alpha-bin"},
			{Name: "beta", Protocol: "stdio", Command: "beta-bin"},
		},
	}
	capsByServer := map[string]mcp.Capabilities{
		"alpha": {Tools: []mcp.Tool{{Name: "fresh_alpha", InputSchema: json.RawMessage(`{}`)}}},
		"beta":  {Tools: []mcp.Tool{{Name: "fresh_beta", InputSchema: json.RawMessage(`{}`)}}},
	}

	var mu sync.Mutex
	counts := map[string]int{}
	closes := map[string]*atomic.Int32{}
	gw := newToolsStateTestGateway(t, cfg, cfgPath, counts, &mu, closes, capsByServer)
	if err := gw.Run(context.Background()); err != nil {
		t.Fatalf("gw.Run: %v", err)
	}

	// Neither alpha (changed hash) nor beta (missing from state) should spawn on startup!
	if counts["alpha"] != 0 || counts["beta"] != 0 {
		t.Fatalf("expected 0 spawns when .nanogate-tools.json exists, got %v", counts)
	}
	tools := gw.Registry().ListTools()
	if len(tools) != 1 || tools[0].Name != "cached_tool" {
		t.Fatalf("expected only cached_tool from state file, got %+v", tools)
	}
}
