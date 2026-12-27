// Package gateway wires config, registry, router, transports and optimizer together.
package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fiandev/nanogate/internal/child"
	"github.com/fiandev/nanogate/internal/config"
	"github.com/fiandev/nanogate/internal/mcp"
	"github.com/fiandev/nanogate/internal/observability"
	"github.com/fiandev/nanogate/internal/pool"
	"github.com/fiandev/nanogate/internal/registry"
	"github.com/fiandev/nanogate/internal/reload"
	"github.com/fiandev/nanogate/internal/router"
	"github.com/fiandev/nanogate/internal/security"
	"github.com/fiandev/nanogate/internal/skills"
	"github.com/fiandev/nanogate/internal/tokensaver"
	"github.com/fiandev/nanogate/internal/transport/northbound"
	"github.com/fiandev/nanogate/internal/transport/southbound"
)

type runner interface {
	Run(ctx context.Context) error
}

type routerHandler struct {
	router *router.Router
}

func (h routerHandler) Handle(ctx context.Context, req mcp.Request, emit func(json.RawMessage) error) (mcp.Response, error) {
	return h.router.Handle(ctx, req, emit)
}

// ServerStatus describes the probe result for a configured downstream server.
type ServerStatus struct {
	Name      string
	Protocol  string
	Ready     bool
	Cached    bool
	Tools     int
	Resources int
	Prompts   int
	Err       error
}

const (
	// probeTimeout bounds each individual child probe during a reload so a
	// single wedged downstream server cannot stall the whole reconciliation.
	probeTimeout = 10 * time.Second
	// maxProbeWorkers bounds reload fan-out for large (100+) server sets.
	maxProbeWorkers = 8
)

// Option customizes Gateway construction. Options are applied before the
// northbound transport is built so injected stdio streams reach that server.
type Option func(*Gateway)

// WithConfigPath records the active nanogate.yaml path for built-in skills and
// env var persistence, even when hot-reload watching is disabled.
func WithConfigPath(path string) Option {
	return func(g *Gateway) {
		g.configPath = path
	}
}

// WithConfigWatch enables hot-reload of path. Zero/negative interval and
// debounce values fall back to the watcher defaults.
func WithConfigWatch(path string, interval, debounce time.Duration) Option {
	return func(g *Gateway) {
		if path != "" {
			g.configPath = path
		}
		g.watchPath = path
		g.watchInterval = interval
		g.watchDebounce = debounce
	}
}

// WithoutConfigWatch explicitly disables config watching (the default).
func WithoutConfigWatch() Option {
	return func(g *Gateway) { g.watchPath = "" }
}

// WithStdio overrides the stdio streams. It is primarily useful for tests;
// without it the gateway uses os.Stdin/os.Stdout as before.
func WithStdio(r io.Reader, w io.Writer) Option {
	return func(g *Gateway) {
		g.stdioR = r
		g.stdioW = w
	}
}

// WithSkillsDir overrides the root directory used for skill quarantine, active
// storage, snapshots, lockfile, revocations, and audit logs.
func WithSkillsDir(dir string) Option {
	return func(g *Gateway) {
		g.skillsDir = dir
	}
}

// WithToolsStatePath overrides the path used to persist discovered MCP tools,
// resources, and prompts across gateway runs. When unset, it defaults to
// registry.DefaultToolsStatePath(configPath).
func WithToolsStatePath(path string) Option {
	return func(g *Gateway) {
		g.toolsStatePath = path
	}
}

// Gateway wires configuration, child lifecycle management, capability registry,
// request router, observability, and the northbound transport server.
type Gateway struct {
	cfg        *config.Config
	logger     *slog.Logger
	metrics    *observability.Metrics
	manager    *child.Manager
	balancer   *pool.Balancer
	registry   *registry.Registry
	router     *router.Router
	security   *security.Engine
	skills     *skills.Manager
	tokenSaver *tokensaver.Manager
	northbound runner
	onReady    func([]ServerStatus)
	hub        *northbound.Hub

	stdioR io.Reader
	stdioW io.Writer

	skillsDir      string
	toolsStatePath string
	configPath     string
	watchPath      string
	watchInterval  time.Duration
	watchDebounce  time.Duration

	// reloadMu serializes reloads and guards cfg/runCtx across Run, watcher
	// emissions and manual ReloadNow calls.
	reloadMu sync.Mutex
	runCtx   context.Context
}

// New constructs a Gateway from cfg and logger. Config watching is disabled.
func New(cfg *config.Config, logger *slog.Logger) (*Gateway, error) {
	return NewWithOptions(cfg, logger)
}

// NewWithStdio constructs a Gateway using custom stdio streams when protocol is stdio.
func NewWithStdio(cfg *config.Config, logger *slog.Logger, r io.Reader, w io.Writer) (*Gateway, error) {
	return NewWithOptions(cfg, logger, WithStdio(r, w))
}

// NewWithOptions constructs a Gateway with optional config watching and
// injectable stdio streams. With no options it behaves exactly like New.
func NewWithOptions(cfg *config.Config, logger *slog.Logger, opts ...Option) (*Gateway, error) {
	if cfg == nil {
		return nil, errors.New("config must not be nil")
	}
	if logger == nil {
		logger = observability.NewLogger("info")
	}

	g := &Gateway{stdioR: os.Stdin, stdioW: os.Stdout}
	for _, opt := range opts {
		if opt != nil {
			opt(g)
		}
	}

	metrics := observability.NewMetrics()
	ts := tokensaver.NewManager(cfg.Gateway.Optimization.TokenSaver, logger)
	factory := func(srv config.Server) (child.Client, error) {
		return southbound.NewClientWithEnv(srv, logger, ts.ChildEnv(os.Getenv("PATH"))...)
	}

	mgr, err := child.NewManager(cfg, factory, metrics, logger)
	if err != nil {
		return nil, fmt.Errorf("create child manager: %w", err)
	}

	bal, err := pool.NewBalancer(cfg, mgr, logger)
	if err != nil {
		return nil, fmt.Errorf("create pool balancer: %w", err)
	}

	reg := registry.New()
	rtr := router.New(reg, bal, metrics)
	if cfg.Gateway.Optimization.TokenSaver.Enabled {
		rtr.SetTokenSaver(ts)
	}
	sec := security.NewEngine(cfg)
	rtr.SetSecurity(sec)
	handler := routerHandler{router: rtr}
	hub := northbound.NewHub(logger)

	var nb runner
	switch cfg.Gateway.Protocol {
	case "", "stdio":
		nb = northbound.NewStdioServer(g.stdioR, g.stdioW, handler, logger, northbound.WithHub(hub))
	case "http":
		nb = northbound.NewHTTPServer(cfg.Gateway.Listen, cfg.Gateway.AuthToken, handler, logger, northbound.WithHub(hub))
	default:
		return nil, fmt.Errorf("unsupported protocol %q", cfg.Gateway.Protocol)
	}

	skillsDir := g.skillsDir
	if skillsDir == "" {
		skillsDir = skills.DefaultStateDir(g.effectiveConfigPath())
	}
	skillMgr := skills.NewManager(skillsDir, logger)

	g.cfg = cfg
	g.logger = logger
	g.metrics = metrics
	g.manager = mgr
	g.balancer = bal
	g.registry = reg
	g.router = rtr
	g.security = sec
	g.skills = skillMgr
	g.tokenSaver = ts
	g.northbound = nb
	g.hub = hub
	g.registerBuiltins()
	return g, nil
}

// Manager returns the underlying child.Manager.
func (g *Gateway) Manager() *child.Manager { return g.manager }

// Balancer returns the underlying pool.Balancer.
func (g *Gateway) Balancer() *pool.Balancer { return g.balancer }

// Registry returns the underlying capability registry.
func (g *Gateway) Registry() *registry.Registry { return g.registry }

// Metrics returns the gateway metrics collector.
func (g *Gateway) Metrics() *observability.Metrics { return g.metrics }

// Notifier returns the hub used to broadcast list-change notifications to
// active northbound sessions.
func (g *Gateway) Notifier() *northbound.Hub { return g.hub }

// TokenSaver returns the gateway's token-saver manager.
func (g *Gateway) TokenSaver() *tokensaver.Manager { return g.tokenSaver }

// Skills returns the gateway's agent skill security manager.
func (g *Gateway) Skills() *skills.Manager { return g.skills }

// ToolsStatePath returns the effective path where cached MCP tools are persisted,
// or empty string when persistence is disabled.
func (g *Gateway) ToolsStatePath() string { return g.effectiveToolsStatePath() }

func (g *Gateway) effectiveToolsStatePath() string {
	if g.toolsStatePath != "" {
		return g.toolsStatePath
	}
	return registry.DefaultToolsStatePath(g.effectiveConfigPath())
}

// SetOnReady registers a callback invoked once initial server probing completes.
func (g *Gateway) SetOnReady(fn func([]ServerStatus)) {
	g.onReady = fn
}

// Run probes configured servers, starts the idle reaper and optional config
// watcher, and serves northbound traffic until ctx is cancelled or the
// northbound server exits.
func (g *Gateway) Run(ctx context.Context) error {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	if g.tokenSaver != nil {
		if err := g.tokenSaver.Init(runCtx); err != nil {
			g.logger.Warn("token saver init failed", "error", err)
		}
	}

	// Keep reloads out until startup probing has populated the registry: a
	// watcher is not started yet, but a manual ReloadNow call may already be
	// waiting on a caller goroutine.
	g.reloadMu.Lock()
	g.runCtx = runCtx
	servers := slices.Clone(g.cfg.MCPServers)
	statePath := g.effectiveToolsStatePath()

	var (
		state           *registry.ToolsState
		stateFileExists bool
		stateMu         sync.Mutex
		dirty           bool
	)
	if statePath != "" {
		if info, err := os.Stat(statePath); err == nil && !info.IsDir() && info.Size() > 0 {
			if loaded, loadErr := registry.LoadToolsState(statePath); loadErr == nil {
				state = loaded
				stateFileExists = true
			} else {
				g.logger.Warn("failed to load tools state; starting fresh", "path", statePath, "error", loadErr)
				state = registry.NewToolsState()
			}
		} else {
			state = registry.NewToolsState()
		}
	}

	statuses := make([]ServerStatus, len(servers))
	var toProbe []int
	for i, srv := range servers {
		st := ServerStatus{
			Name:     srv.Name,
			Protocol: srv.Protocol,
		}
		if stateFileExists {
			if cachedCaps, ok := state.GetCached(srv.Name); ok {
				g.registry.SetServer(srv.Name, srv.NamespacePrefix, cachedCaps)
				g.logger.Info("child loaded from tools state",
					"server", srv.Name,
					"tools", len(cachedCaps.Tools),
					"resources", len(cachedCaps.Resources),
					"prompts", len(cachedCaps.Prompts),
				)
				st.Ready = true
				st.Cached = true
				st.Tools = len(cachedCaps.Tools)
				st.Resources = len(cachedCaps.Resources)
				st.Prompts = len(cachedCaps.Prompts)
			} else {
				g.logger.Info("child skipped on startup; not in tools state",
					"server", srv.Name,
					"hint", "run `nanogate tools refresh` or hot-reload config",
				)
			}
			statuses[i] = st
			continue
		}
		statuses[i] = st
		toProbe = append(toProbe, i)
	}

	if len(toProbe) > 0 {
		workers := maxProbeWorkers
		if len(toProbe) < workers {
			workers = len(toProbe)
		}
		jobs := make(chan int, len(toProbe))
		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for idx := range jobs {
					s := servers[idx]
					st := statuses[idx]
					if err := ctx.Err(); err != nil {
						st.Err = err
						statuses[idx] = st
						continue
					}
					probeCtx, probeCancel := context.WithTimeout(ctx, defaultRefreshTimeout)
					caps, err := g.probeLogicalServerForceClose(probeCtx, s)
					probeCancel()
					if err != nil {
						g.logger.Warn("child probe failed", "server", s.Name, "error", err)
						st.Err = err
						statuses[idx] = st
						continue
					}
					g.registry.SetServer(s.Name, s.NamespacePrefix, caps)
					if state != nil {
						stateMu.Lock()
						state.Set(s, caps, time.Now())
						dirty = true
						stateMu.Unlock()
					}
					g.logger.Info("child probed",
						"server", s.Name,
						"tools", len(caps.Tools),
						"resources", len(caps.Resources),
						"prompts", len(caps.Prompts),
					)
					st.Ready = true
					st.Tools = len(caps.Tools)
					st.Resources = len(caps.Resources)
					st.Prompts = len(caps.Prompts)
					statuses[idx] = st
				}
			}()
		}
		for _, idx := range toProbe {
			jobs <- idx
		}
		close(jobs)
		wg.Wait()
	}
	if state != nil && (dirty || state.Prune(servers)) {
		if err := registry.SaveToolsState(statePath, state); err != nil {
			g.logger.Warn("failed to save tools state", "path", statePath, "error", err)
		} else {
			g.logger.Info("saved tools state", "path", statePath, "servers", len(state.Servers))
		}
	}
	g.reloadMu.Unlock()

	if ctx.Err() != nil {
		_ = g.manager.Close()
		return nil
	}

	if g.onReady != nil {
		g.onReady(statuses)
	}

	// Start watching only after startup probing so a reload cannot race the
	// initial registry population.
	var watcherDone chan struct{}
	if g.watchPath != "" {
		watcherDone = make(chan struct{})
		w := reload.New(g.watchPath,
			reload.WithInterval(g.watchInterval),
			reload.WithDebounce(g.watchDebounce),
		)
		go func() {
			defer close(watcherDone)
			if err := w.Run(runCtx, func(emitCtx context.Context, ev reload.Event) {
				if err := g.applyReload(emitCtx, ev); err != nil {
					g.logger.Error("config reload failed",
						"path", ev.Path, "version", ev.Version, "error", err)
				}
			}); err != nil {
				g.logger.Error("config watcher stopped", "path", g.watchPath, "error", err)
			}
		}()
	}

	// Cancel first, then join: a reload already in progress must finish (and
	// may be draining a child) before any client is closed by manager.Close.
	stopWatcher := func() {
		cancel()
		if watcherDone != nil {
			<-watcherDone
		}
	}
	defer stopWatcher()

	g.manager.Start(runCtx)
	g.balancer.Start(runCtx)
	runErr := g.northbound.Run(runCtx)

	stopWatcher()
	if closeErr := g.balancer.Close(); closeErr != nil {
		g.logger.Error("pool balancer close error", "error", closeErr)
	}
	if closeErr := g.manager.Close(); closeErr != nil {
		g.logger.Error("child manager close error", "error", closeErr)
	}

	snap := g.metrics.Snapshot()
	g.logger.Info("gateway stopped",
		"total_requests", snap.TotalRequests,
		"total_errors", snap.TotalErrors,
		"active_children", snap.ActiveChildren,
		"ram_saved_bytes", snap.RAMSavedBytes,
	)

	return runErr
}

// ReloadNow loads the watched config file and applies it as a synthetic event.
// It is the hook for manual triggers such as SIGHUP.
func (g *Gateway) ReloadNow(ctx context.Context) error {
	// Hold reloadMu across the load as well as the apply: a watcher event
	// cannot then land in the window between reading the file and applying it
	// and be overwritten by an older snapshot.
	g.reloadMu.Lock()
	defer g.reloadMu.Unlock()

	path := g.watchPath
	if path == "" {
		return errors.New("config watch is not configured; cannot reload")
	}

	cfg, err := config.Load(path)
	if err != nil {
		return g.applyReloadLocked(ctx, reload.Event{
			Path: path,
			Err:  fmt.Errorf("load config %q: %w", path, err),
		})
	}
	return g.applyReloadLocked(ctx, reload.Event{Path: path, Config: cfg})
}

// reloadOutcome is the per-change result of one reconciliation pass.
type reloadOutcome struct {
	change       reload.Change
	ok           bool
	caps         mcp.Capabilities
	err          error
	rolledBack   bool
	keepLastGood bool
}

// applyReload atomically reconciles manager, registry and config with ev.
// A bad event leaves the last-good state untouched; a partially failing set
// of server changes publishes only the servers with good capabilities.
func (g *Gateway) applyReload(ctx context.Context, ev reload.Event) error {
	g.reloadMu.Lock()
	defer g.reloadMu.Unlock()
	return g.applyReloadLocked(ctx, ev)
}

// applyReloadLocked implements applyReload. The caller must hold reloadMu.
func (g *Gateway) applyReloadLocked(ctx context.Context, ev reload.Event) error {
	if ev.Err != nil || ev.Config == nil {
		err := ev.Err
		if err == nil {
			err = errors.New("reload event has no config")
		}
		g.logger.Error("config reload rejected",
			"path", ev.Path, "version", ev.Version, "error", err)
		g.metrics.RecordReload(false, 0, 0, 0)
		return fmt.Errorf("reload config %q (version %d): %w", ev.Path, ev.Version, err)
	}

	if g.security != nil {
		g.security.UpdateConfig(ev.Config)
	}

	diff := reload.DiffConfigs(g.cfg, ev.Config)
	if diff.GatewayOnly {
		changed := changedGatewayFields(g.cfg.Gateway, ev.Config.Gateway)
		var restartFields []string
		for _, f := range changed {
			if f == "Security" {
				g.logger.Info("gateway security policy hot-reloaded")
				continue
			}
			restartFields = append(restartFields, f)
		}
		if len(restartFields) > 0 {
			// Gateway settings (protocol, listen, auth, optimization) require a
			// restart, even when server changes are applied in the same reload.
			// Log only changed field names, never their values.
			g.logger.Info("restart required for changed gateway settings",
				"changed_fields", restartFields)
		}
	}
	if !diff.HasServerChanges() {
		g.cfg.Gateway.Security = ev.Config.Gateway.Security
		return nil
	}

	if ctx == nil {
		ctx = context.Background()
	}
	runCtx := g.runCtx
	if runCtx == nil {
		runCtx = ctx
	}

	oldCaps := g.registry.Snapshot()
	oldNames := g.exposedNames()

	outcomes := make([]reloadOutcome, len(diff.Changes))
	// Retire removed and updated (or removed/changed pool) instances
	// sequentially: draining blocks new calls while in-flight calls finish
	// naturally. Unaffected pool instances keep running untouched.
	for i, ch := range diff.Changes {
		outcomes[i].change = ch
		switch ch.Kind {
		case reload.Removed:
			if err := g.retireServerInstances(runCtx, ch.Name, ch.Before.ResolvedInstances()); err != nil {
				outcomes[i].err = err
				outcomes[i].keepLastGood = true
				_ = g.balancer.SetServer(ch.Before)
				continue
			}
			g.balancer.RemoveServer(ch.Name)
			outcomes[i].ok = true
		case reload.Updated:
			toRetire := diffUpdatedInstances(ch.Before.ResolvedInstances(), ch.After.ResolvedInstances())
			if err := g.retireServerInstances(runCtx, ch.Name, toRetire); err != nil {
				outcomes[i].err = err
				outcomes[i].keepLastGood = true
				_ = g.balancer.SetServer(ch.Before)
				continue
			}
		}
	}

	probeJobs := make([]int, 0, len(outcomes))
	for i, out := range outcomes {
		if out.err == nil && (out.change.Kind == reload.Added || out.change.Kind == reload.Updated) {
			probeJobs = append(probeJobs, i)
		}
	}
	if len(probeJobs) > 0 {
		workers := maxProbeWorkers
		if len(probeJobs) < workers {
			workers = len(probeJobs)
		}
		jobs := make(chan int, len(probeJobs))
		var probeWG sync.WaitGroup
		for w := 0; w < workers; w++ {
			probeWG.Add(1)
			go func() {
				defer probeWG.Done()
				for i := range jobs {
					g.probeChange(ctx, runCtx, &outcomes[i])
				}
			}()
		}
		for _, i := range probeJobs {
			jobs <- i
		}
		close(jobs)
		probeWG.Wait()
	}

	published := make(map[string]registry.ServerCapabilities, len(oldCaps))
	for _, s := range oldCaps {
		published[s.Name] = s
	}
	applied := make(map[string]config.Server, len(ev.Config.MCPServers))
	for _, s := range diff.Unchanged {
		applied[s.Name] = s
	}

	var (
		added, updated, removed int
		errs                    []error
	)
	for _, out := range outcomes {
		ch := out.change
		if out.err != nil {
			errs = append(errs, out.err)
			g.logger.Warn("reload change failed",
				"server", ch.Name, "kind", changeKindName(ch.Kind), "error", out.err)
		}
		switch ch.Kind {
		case reload.Added:
			if out.ok {
				published[ch.Name] = registry.ServerCapabilities{
					Name:            ch.Name,
					NamespacePrefix: ch.After.NamespacePrefix,
					Caps:            out.caps,
				}
				applied[ch.Name] = ch.After
				added++
			} else {
				delete(published, ch.Name)
			}
		case reload.Updated:
			switch {
			case out.ok:
				published[ch.Name] = registry.ServerCapabilities{
					Name:            ch.Name,
					NamespacePrefix: ch.After.NamespacePrefix,
					Caps:            out.caps,
				}
				applied[ch.Name] = ch.After
				updated++
			case out.rolledBack, out.keepLastGood:
				// Keep the last known-good caps (already in published) and
				// definition for this server so a later reload can retry.
				applied[ch.Name] = ch.Before
			default:
				delete(published, ch.Name)
			}
		case reload.Removed:
			if out.keepLastGood {
				// Retire failed: withdraw nothing, including the config entry.
				applied[ch.Name] = ch.Before
			} else {
				delete(published, ch.Name)
				if out.ok {
					removed++
				}
			}
		}
	}

	newCaps := make([]registry.ServerCapabilities, 0, len(published))
	for _, s := range published {
		newCaps = append(newCaps, s)
	}
	slices.SortFunc(newCaps, func(a, b registry.ServerCapabilities) int {
		return strings.Compare(a.Name, b.Name)
	})

	// Single atomic publish point for tools/resources/prompts.
	g.registry.ReplaceAll(newCaps)

	// Notify only for categories whose exposed names (including namespaces
	// and collision suffixes) actually changed.
	newNames := g.exposedNames()
	for _, n := range []struct {
		method  string
		changed bool
	}{
		{method: "notifications/tools/list_changed", changed: !maps.Equal(oldNames.tools, newNames.tools)},
		{method: "notifications/resources/list_changed", changed: !maps.Equal(oldNames.resources, newNames.resources)},
		{method: "notifications/prompts/list_changed", changed: !maps.Equal(oldNames.prompts, newNames.prompts)},
	} {
		if !n.changed {
			continue
		}
		if err := g.hub.Broadcast(mcp.Notification{
			JSONRPC: mcp.JSONRPCVersion,
			Method:  n.method,
		}); err != nil {
			g.logger.Warn("reload notification failed", "method", n.method, "error", err)
		}
	}

	// Keep last-good gateway settings: those are not reloadable. Only server
	// definitions that applied successfully become the new config.
	next := *ev.Config
	next.Gateway = g.cfg.Gateway
	next.MCPServers = make([]config.Server, 0, len(applied))
	// Include names kept by a failed Retire even though the new config omits
	// them, so last-good definitions survive for a later retry. Old order is
	// kept first, then any newly added names.
	seen := make(map[string]struct{}, len(applied))
	appendApplied := func(name string) {
		if _, dup := seen[name]; dup {
			return
		}
		if def, ok := applied[name]; ok {
			seen[name] = struct{}{}
			next.MCPServers = append(next.MCPServers, def)
		}
	}
	for _, s := range g.cfg.MCPServers {
		appendApplied(s.Name)
	}
	for _, s := range ev.Config.MCPServers {
		appendApplied(s.Name)
	}
	g.cfg = &next
	g.syncToolsStateAfterReload(outcomes, next.MCPServers)

	success := len(errs) == 0
	g.metrics.RecordReload(success, added, updated, removed)
	g.logger.Info("config reload applied",
		"version", ev.Version,
		"added", added, "updated", updated, "removed", removed,
		"success", success,
	)
	if !success {
		return fmt.Errorf("apply config reload version %d: %w", ev.Version, errors.Join(errs...))
	}
	return nil
}

// RefreshOptions customizes RefreshTools.
type RefreshOptions struct {
	// Server restricts refreshing to a single named server when non-empty.
	Server string
	// Timeout bounds each individual server probe. Defaults to 30s when <= 0.
	Timeout time.Duration
	// Concurrency bounds how many servers are probed in parallel goroutines.
	// Defaults to maxProbeWorkers (8) when <= 0, capped at len(targets).
	Concurrency int
}

const defaultRefreshTimeout = 30 * time.Second

// RefreshTools probes configured downstream MCP servers (or only opts.Server)
// concurrently using a bounded goroutine pool, immediately stops/kills each
// spawned subprocess after reading its capabilities, updates the in-memory
// registry, and persists the merged tools state to disk when configured.
func (g *Gateway) RefreshTools(ctx context.Context, opts RefreshOptions) ([]ServerStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultRefreshTimeout
	}

	g.reloadMu.Lock()
	defer g.reloadMu.Unlock()

	allServers := slices.Clone(g.cfg.MCPServers)
	targets := allServers
	if opts.Server != "" {
		var matched []config.Server
		for _, s := range allServers {
			if s.Name == opts.Server {
				matched = append(matched, s)
				break
			}
		}
		if len(matched) == 0 {
			return nil, fmt.Errorf("unknown server %q", opts.Server)
		}
		targets = matched
	}

	statePath := g.effectiveToolsStatePath()
	var state *registry.ToolsState
	if statePath != "" {
		g.logger.Info("loading tools state", "path", statePath)
		state = g.loadToolsState(statePath)
	}

	statuses := make([]ServerStatus, len(targets))
	results := make([]mcp.Capabilities, len(targets))
	okFlags := make([]bool, len(targets))

	refreshStart := time.Now()
	if len(targets) > 0 {
		workers := opts.Concurrency
		if workers <= 0 {
			workers = maxProbeWorkers
		}
		if len(targets) < workers {
			workers = len(targets)
		}
		g.logger.Info("starting tools refresh",
			"servers", len(targets),
			"workers", workers,
			"timeout", timeout.String(),
		)
		jobs := make(chan int, len(targets))
		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := range jobs {
					s := targets[i]
					st := ServerStatus{
						Name:     s.Name,
						Protocol: s.Protocol,
					}
					if err := ctx.Err(); err != nil {
						st.Err = err
						statuses[i] = st
						g.logger.Warn("refresh server canceled", "server", s.Name, "error", err)
						continue
					}
					start := time.Now()
					g.logger.Info("refreshing server", "server", s.Name, "protocol", s.Protocol)
					probeCtx, cancel := context.WithTimeout(ctx, timeout)
					caps, err := g.probeLogicalServerForceClose(probeCtx, s)
					cancel()
					durMs := time.Since(start).Milliseconds()
					if err != nil {
						st.Err = err
						statuses[i] = st
						g.logger.Warn("refresh server failed",
							"server", s.Name,
							"protocol", s.Protocol,
							"duration_ms", durMs,
							"error", err,
						)
						continue
					}
					results[i] = caps
					okFlags[i] = true
					st.Ready = true
					st.Tools = len(caps.Tools)
					st.Resources = len(caps.Resources)
					st.Prompts = len(caps.Prompts)
					statuses[i] = st
					g.logger.Info("refreshed server",
						"server", s.Name,
						"protocol", s.Protocol,
						"tools", st.Tools,
						"resources", st.Resources,
						"prompts", st.Prompts,
						"duration_ms", durMs,
					)
				}
			}()
		}
		for i := range targets {
			jobs <- i
		}
		close(jobs)
		wg.Wait()
	}

	var (
		errs    []error
		dirty   bool
		okCount int
	)
	now := time.Now()
	for i, s := range targets {
		if !okFlags[i] {
			errs = append(errs, fmt.Errorf("refresh server %s: %w", s.Name, statuses[i].Err))
			continue
		}
		okCount++
		g.registry.SetServer(s.Name, s.NamespacePrefix, results[i])
		if state != nil {
			state.Set(s, results[i], now)
			dirty = true
		}
	}

	if state != nil {
		pruned := state.Prune(allServers)
		if dirty || pruned || len(targets) == 0 {
			if err := registry.SaveToolsState(statePath, state); err != nil {
				errs = append(errs, fmt.Errorf("save tools state %q: %w", statePath, err))
			} else {
				g.logger.Info("saved tools state", "path", statePath, "servers", len(state.Servers), "pruned", pruned)
			}
		}
	}

	g.logger.Info("tools refresh complete",
		"total", len(targets),
		"ok", okCount,
		"failed", len(targets)-okCount,
		"duration_ms", time.Since(refreshStart).Milliseconds(),
	)

	if g.hub != nil && dirty {
		for _, method := range []string{
			"notifications/tools/list_changed",
			"notifications/resources/list_changed",
			"notifications/prompts/list_changed",
		} {
			if err := g.hub.Broadcast(mcp.Notification{
				JSONRPC: mcp.JSONRPCVersion,
				Method:  method,
			}); err != nil {
				g.logger.Warn("refresh notification failed", "method", method, "error", err)
			}
		}
	}

	if len(errs) > 0 {
		return statuses, errors.Join(errs...)
	}
	return statuses, nil
}

func (g *Gateway) loadToolsState(path string) *registry.ToolsState {
	st, err := registry.LoadToolsState(path)
	if err != nil {
		g.logger.Warn("failed to load tools state; starting fresh", "path", path, "error", err)
		return registry.NewToolsState()
	}
	return st
}

func (g *Gateway) syncToolsStateAfterReload(outcomes []reloadOutcome, active []config.Server) {
	statePath := g.effectiveToolsStatePath()
	if statePath == "" {
		return
	}
	state := g.loadToolsState(statePath)
	now := time.Now()
	dirty := false
	for _, out := range outcomes {
		ch := out.change
		switch ch.Kind {
		case reload.Added, reload.Updated:
			if out.ok {
				state.Set(ch.After, out.caps, now)
				dirty = true
			}
		case reload.Removed:
			if out.ok && !out.keepLastGood {
				state.Delete(ch.Name)
				dirty = true
			}
		}
	}
	if state.Prune(active) {
		dirty = true
	}
	if !dirty {
		return
	}
	if err := registry.SaveToolsState(statePath, state); err != nil {
		g.logger.Warn("failed to persist tools state after reload", "path", statePath, "error", err)
	}
}

// probeLogicalServerForceClose probes instances of srv and immediately stops
// each spawned subprocess regardless of lazy_load.
func (g *Gateway) probeLogicalServerForceClose(ctx context.Context, srv config.Server) (mcp.Capabilities, error) {
	instances := srv.ResolvedInstances()
	var errs []error
	for _, inst := range instances {
		caps, err := g.manager.ProbeAndClose(ctx, inst.Name)
		if err == nil {
			return caps, nil
		}
		errs = append(errs, fmt.Errorf("instance %s: %w", inst.Name, err))
	}
	return mcp.Capabilities{}, errors.Join(errs...)
}

func (g *Gateway) retireServerInstances(ctx context.Context, serverName string, instances []config.Server) error {
	var retired []config.Server
	for _, inst := range instances {
		g.balancer.MarkDraining(serverName, inst.Name)
		if err := g.manager.Retire(ctx, inst.Name); err != nil {
			retireErr := fmt.Errorf("retire server %s: %w", inst.Name, err)
			if _, ok := g.manager.State(inst.Name); !ok {
				if addErr := g.manager.Add(inst); addErr != nil {
					retireErr = errors.Join(retireErr,
						fmt.Errorf("restore server %s after failed retire: %w", inst.Name, addErr))
				}
			}
			for _, prev := range retired {
				if addErr := g.manager.Add(prev); addErr != nil {
					retireErr = errors.Join(retireErr,
						fmt.Errorf("restore server %s after failed retire: %w", prev.Name, addErr))
				}
			}
			return retireErr
		}
		retired = append(retired, inst)
	}
	return nil
}

// diffUpdatedInstances returns instances from before that were removed or
// modified in after. Unchanged instances are excluded so they are not drained.
func diffUpdatedInstances(before, after []config.Server) []config.Server {
	afterMap := make(map[string]config.Server, len(after))
	for _, inst := range after {
		afterMap[inst.Name] = inst
	}
	var toRetire []config.Server
	for _, b := range before {
		a, ok := afterMap[b.Name]
		if !ok || !reflect.DeepEqual(b, a) {
			toRetire = append(toRetire, b)
		}
	}
	return toRetire
}

// probeChange adds and probes one logical server (or its newly added/changed
// pool instances), rolling back on failure so a bad downstream definition never
// becomes visible to northbound clients.
func (g *Gateway) probeChange(ctx, runCtx context.Context, out *reloadOutcome) {
	name := out.change.Name
	probeCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()

	afterInsts := out.change.After.ResolvedInstances()
	var toAdd []config.Server
	var retiredBefore []config.Server

	if out.change.Kind == reload.Added {
		toAdd = afterInsts
	} else {
		beforeInsts := out.change.Before.ResolvedInstances()
		beforeMap := make(map[string]config.Server, len(beforeInsts))
		for _, b := range beforeInsts {
			beforeMap[b.Name] = b
		}
		for _, a := range afterInsts {
			b, ok := beforeMap[a.Name]
			if !ok || !reflect.DeepEqual(b, a) {
				toAdd = append(toAdd, a)
			}
		}
		retiredBefore = diffUpdatedInstances(beforeInsts, afterInsts)
	}

	var added []config.Server
	for _, inst := range toAdd {
		if err := g.manager.Add(inst); err != nil {
			out.err = fmt.Errorf("add server %s: %w", inst.Name, err)
			g.rollbackProbe(runCtx, out, added, retiredBefore)
			return
		}
		added = append(added, inst)
	}

	// Probe newly added/changed instances if any; otherwise (e.g. strategy or
	// namespace_prefix change only, or instance removal) probe the surviving pool.
	probeTargets := added
	if len(probeTargets) == 0 {
		probeTargets = afterInsts
	}

	var (
		caps mcp.Capabilities
		err  error
	)
	var probeErrs []error
	for _, inst := range probeTargets {
		caps, err = g.manager.ProbeAndClose(probeCtx, inst.Name)
		if err == nil {
			break
		}
		probeErrs = append(probeErrs, fmt.Errorf("instance %s: %w", inst.Name, err))
	}
	if err == nil {
		if balErr := g.balancer.SetServer(out.change.After); balErr != nil {
			out.err = fmt.Errorf("update pool %s: %w", name, balErr)
			g.rollbackProbe(runCtx, out, added, retiredBefore)
			return
		}
		out.ok = true
		out.caps = caps
		return
	}

	out.err = fmt.Errorf("probe server %s: %w", name, errors.Join(probeErrs...))
	g.rollbackProbe(runCtx, out, added, retiredBefore)
}

func (g *Gateway) rollbackProbe(runCtx context.Context, out *reloadOutcome, added, retiredBefore []config.Server) {
	var rollbackErrs []error
	for _, inst := range added {
		if rbErr := g.manager.Retire(runCtx, inst.Name); rbErr != nil {
			rollbackErrs = append(rollbackErrs, fmt.Errorf("rollback retire server %s: %w", inst.Name, rbErr))
		}
	}
	if out.change.Kind == reload.Updated {
		allRestored := true
		for _, inst := range retiredBefore {
			if addErr := g.manager.Add(inst); addErr != nil {
				allRestored = false
				rollbackErrs = append(rollbackErrs, fmt.Errorf("rollback add server %s: %w", inst.Name, addErr))
			}
		}
		if balErr := g.balancer.SetServer(out.change.Before); balErr != nil {
			allRestored = false
			rollbackErrs = append(rollbackErrs, fmt.Errorf("rollback pool %s: %w", out.change.Name, balErr))
		}
		if allRestored {
			out.rolledBack = true
		}
	}
	if len(rollbackErrs) > 0 {
		out.err = errors.Join(append([]error{out.err}, rollbackErrs...)...)
	}
}

type exposedNames struct {
	tools     map[string]struct{}
	resources map[string]struct{}
	prompts   map[string]struct{}
}

func (g *Gateway) exposedNames() exposedNames {
	return exposedNames{
		tools:     itemNames(g.registry.ListTools(), func(t mcp.Tool) string { return t.Name }),
		resources: itemNames(g.registry.ListResources(), func(r mcp.Resource) string { return r.URI }),
		prompts:   itemNames(g.registry.ListPrompts(), func(p mcp.Prompt) string { return p.Name }),
	}
}

func itemNames[T any](items []T, key func(T) string) map[string]struct{} {
	out := make(map[string]struct{}, len(items))
	for _, item := range items {
		out[key(item)] = struct{}{}
	}
	return out
}

func changeKindName(k reload.ChangeKind) string {
	switch k {
	case reload.Added:
		return "added"
	case reload.Updated:
		return "updated"
	case reload.Removed:
		return "removed"
	default:
		return "unknown"
	}
}

// changedGatewayFields reports only field names, never values, so secrets in
// the config can never reach the logs.
func changedGatewayFields(old, next config.Gateway) []string {
	ov, nv := reflect.ValueOf(old), reflect.ValueOf(next)
	var fields []string
	for i := 0; i < ov.NumField(); i++ {
		if !reflect.DeepEqual(ov.Field(i).Interface(), nv.Field(i).Interface()) {
			fields = append(fields, ov.Type().Field(i).Name)
		}
	}
	return fields
}
