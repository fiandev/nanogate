// Package child manages downstream MCP server lifecycles: lazy spawn, fault
package child

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/fiandev/nanogate/internal/config"
	"github.com/fiandev/nanogate/internal/mcp"
	"github.com/fiandev/nanogate/internal/observability"
	"github.com/fiandev/nanogate/internal/optimize"
)

// Client is the southbound MCP transport interface for a single child server.
type Client interface {
	Start(context.Context) error
	Call(context.Context, mcp.Request) (mcp.Response, error)
	CallStream(context.Context, mcp.Request, func(json.RawMessage) error) error
	Notify(context.Context, mcp.Notification) error
	Close() error
}

// ClientFactory constructs a Client for a configured downstream server.
type ClientFactory func(config.Server) (Client, error)

// State represents the lifecycle state of a child server.
type State string

const (
	StateStopped  State = "stopped"
	StateStarting State = "starting"
	StateRunning  State = "running"
	StateFailed   State = "failed"
)

type entry struct {
	mu          sync.Mutex
	cfg         config.Server
	state       State
	client      Client
	activeCalls int
	lastUsed    time.Time
	lastErr     error
	startDone   chan struct{}
}

// Option configures a Manager.
type Option func(*Manager)

// WithIdleTimeout overrides the idle timeout from config.
func WithIdleTimeout(d time.Duration) Option {
	return func(m *Manager) {
		m.idleTimeout = d
	}
}

// WithReaperInterval overrides the idle reaper check interval.
func WithReaperInterval(d time.Duration) Option {
	return func(m *Manager) {
		m.reaperInterval = d
	}
}

// Manager manages downstream MCP server lifecycles, singleflight lazy spawn,
// fault isolation, and idle pruning.
type Manager struct {
	servers        map[string]*entry
	factory        ClientFactory
	metrics        *observability.Metrics
	logger         *slog.Logger
	reaper         *optimize.Reaper
	idleTimeout    time.Duration
	reaperInterval time.Duration
	now            func() time.Time

	mu     sync.Mutex
	ctx    context.Context
	cancel context.CancelFunc
	closed bool
}

// NewManager creates a Manager for the servers in cfg.
func NewManager(
	cfg *config.Config,
	factory ClientFactory,
	metrics *observability.Metrics,
	logger *slog.Logger,
	opts ...Option,
) (*Manager, error) {
	if cfg == nil {
		return nil, errors.New("config must not be nil")
	}
	if factory == nil {
		return nil, errors.New("client factory must not be nil")
	}
	if metrics == nil {
		metrics = observability.NewMetrics()
	}
	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}

	m := &Manager{
		servers:     make(map[string]*entry, len(cfg.MCPServers)),
		factory:     factory,
		metrics:     metrics,
		logger:      logger,
		idleTimeout: time.Duration(cfg.Gateway.Optimization.IdleTimeoutSeconds) * time.Second,
		now:         time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}

	for _, srv := range cfg.MCPServers {
		m.servers[srv.Name] = &entry{
			cfg:   srv,
			state: StateStopped,
		}
	}

	m.reaper = optimize.NewReaper(m.idleTimeout, m.reaperInterval, m.idleCandidates, m.stopIdle)
	m.syncResourceMetrics()
	return m, nil
}

// Start begins background idle pruning and starts any non-lazy servers.
func (m *Manager) Start(ctx context.Context) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	runCtx, cancel := context.WithCancel(ctx)
	m.ctx = runCtx
	m.cancel = cancel
	m.mu.Unlock()

	m.reaper.Start(runCtx)

	for name, e := range m.servers {
		if !e.cfg.IsLazyLoad() {
			client, err := m.acquire(runCtx, e)
			if err != nil {
				m.logger.Warn("eager child start failed", "server", name, "error", err)
				continue
			}
			m.release(e, client, nil)
		}
	}
}

// State returns the current lifecycle state of the named server.
func (m *Manager) State(server string) (State, bool) {
	e, ok := m.servers[server]
	if !ok {
		return "", false
	}
	e.mu.Lock()
	s := e.state
	e.mu.Unlock()
	return s, true
}

// Call dispatches a JSON-RPC request to the named child server, lazily
// spawning it if needed with singleflight deduplication.
func (m *Manager) Call(ctx context.Context, server string, req mcp.Request) (mcp.Response, error) {
	e, ok := m.servers[server]
	if !ok {
		return mcp.Response{}, fmt.Errorf("unknown server %q", server)
	}

	start := time.Now()
	client, err := m.acquire(ctx, e)
	if err != nil {
		m.metrics.RecordRequest(server, time.Since(start), err)
		return mcp.Response{}, err
	}

	resp, callErr := client.Call(ctx, req)
	m.release(e, client, callErr)
	m.metrics.RecordRequest(server, time.Since(start), callErr)
	if callErr != nil {
		return mcp.Response{}, fmt.Errorf("server %s call %s: %w", server, req.Method, callErr)
	}
	return resp, nil
}

// CallStream dispatches a streaming JSON-RPC request to the named child server.
func (m *Manager) CallStream(ctx context.Context, server string, req mcp.Request, onChunk func(json.RawMessage) error) error {
	e, ok := m.servers[server]
	if !ok {
		return fmt.Errorf("unknown server %q", server)
	}

	start := time.Now()
	client, err := m.acquire(ctx, e)
	if err != nil {
		m.metrics.RecordRequest(server, time.Since(start), err)
		return err
	}

	callErr := client.CallStream(ctx, req, onChunk)
	m.release(e, client, callErr)
	m.metrics.RecordRequest(server, time.Since(start), callErr)
	if callErr != nil {
		return fmt.Errorf("server %s stream %s: %w", server, req.Method, callErr)
	}
	return nil
}

// Notify sends a JSON-RPC notification to the named child server.
func (m *Manager) Notify(ctx context.Context, server string, notif mcp.Notification) error {
	e, ok := m.servers[server]
	if !ok {
		return fmt.Errorf("unknown server %q", server)
	}

	start := time.Now()
	client, err := m.acquire(ctx, e)
	if err != nil {
		m.metrics.RecordRequest(server, time.Since(start), err)
		return err
	}

	notifyErr := client.Notify(ctx, notif)
	m.release(e, client, notifyErr)
	m.metrics.RecordRequest(server, time.Since(start), notifyErr)
	if notifyErr != nil {
		return fmt.Errorf("server %s notify %s: %w", server, notif.Method, notifyErr)
	}
	return nil
}

// Probe spawns the server if needed, queries tools/list, resources/list, and
// prompts/list (ignoring MethodNotFound), and stops it immediately if lazy_load is true.
func (m *Manager) Probe(ctx context.Context, server string) (mcp.Capabilities, error) {
	e, ok := m.servers[server]
	if !ok {
		return mcp.Capabilities{}, fmt.Errorf("unknown server %q", server)
	}

	client, err := m.acquire(ctx, e)
	if err != nil {
		return mcp.Capabilities{}, err
	}

	var caps mcp.Capabilities
	probeMethods := []struct {
		method string
		parse  func(json.RawMessage) error
	}{
		{
			method: "tools/list",
			parse: func(raw json.RawMessage) error {
				if len(raw) == 0 {
					return nil
				}
				var res mcp.ListToolsResult
				if err := json.Unmarshal(raw, &res); err != nil {
					return err
				}
				caps.Tools = res.Tools
				return nil
			},
		},
		{
			method: "resources/list",
			parse: func(raw json.RawMessage) error {
				if len(raw) == 0 {
					return nil
				}
				var res mcp.ListResourcesResult
				if err := json.Unmarshal(raw, &res); err != nil {
					return err
				}
				caps.Resources = res.Resources
				return nil
			},
		},
		{
			method: "prompts/list",
			parse: func(raw json.RawMessage) error {
				if len(raw) == 0 {
					return nil
				}
				var res mcp.ListPromptsResult
				if err := json.Unmarshal(raw, &res); err != nil {
					return err
				}
				caps.Prompts = res.Prompts
				return nil
			},
		},
	}

	for i, pm := range probeMethods {
		start := time.Now()
		req := mcp.Request{
			JSONRPC: mcp.JSONRPCVersion,
			ID:      json.RawMessage(fmt.Sprintf("%d", i+1)),
			Method:  pm.method,
		}
		resp, callErr := client.Call(ctx, req)
		m.metrics.RecordRequest(server, time.Since(start), callErr)
		if callErr != nil {
			m.release(e, client, callErr)
			return mcp.Capabilities{}, fmt.Errorf("probe %s %s: %w", server, pm.method, callErr)
		}
		if resp.Error != nil {
			if resp.Error.Code == mcp.MethodNotFound {
				continue
			}
			m.release(e, client, nil)
			return mcp.Capabilities{}, fmt.Errorf("probe %s %s: %w", server, pm.method, resp.Error)
		}
		if err := pm.parse(resp.Result); err != nil {
			m.release(e, client, nil)
			return mcp.Capabilities{}, fmt.Errorf("probe %s %s decode: %w", server, pm.method, err)
		}
	}

	m.release(e, client, nil)
	if e.cfg.IsLazyLoad() {
		m.stopIfIdle(e)
	}
	return caps, nil
}

// Close stops the idle reaper and cleanly closes all running child servers.
func (m *Manager) Close() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	cancel := m.cancel
	m.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	m.reaper.Stop()

	var errs []error
	for _, e := range m.servers {
		e.mu.Lock()
		for e.state == StateStarting && e.startDone != nil {
			ch := e.startDone
			e.mu.Unlock()
			<-ch
			e.mu.Lock()
		}
		c := e.client
		e.client = nil
		e.state = StateStopped
		e.mu.Unlock()

		if c != nil {
			if err := c.Close(); err != nil {
				errs = append(errs, fmt.Errorf("close server %s: %w", e.cfg.Name, err))
			}
		}
	}

	m.syncResourceMetrics()
	return errors.Join(errs...)
}

func (m *Manager) isClosed() bool {
	m.mu.Lock()
	c := m.closed
	m.mu.Unlock()
	return c
}

func (m *Manager) lifecycleCtx(fallback context.Context) context.Context {
	m.mu.Lock()
	ctx := m.ctx
	m.mu.Unlock()
	if ctx != nil {
		return ctx
	}
	if fallback != nil {
		return fallback
	}
	return context.Background()
}

func (m *Manager) acquire(ctx context.Context, e *entry) (Client, error) {
	if m.isClosed() {
		return nil, errors.New("child manager closed")
	}

	e.mu.Lock()
	for {
		if m.isClosed() {
			e.mu.Unlock()
			return nil, errors.New("child manager closed")
		}
		if e.state == StateRunning && e.client != nil {
			e.activeCalls++
			c := e.client
			e.mu.Unlock()
			return c, nil
		}
		if e.state == StateStarting {
			ch := e.startDone
			e.mu.Unlock()
			select {
			case <-ch:
			case <-ctx.Done():
				return nil, fmt.Errorf("wait for server %s start: %w", e.cfg.Name, ctx.Err())
			}
			e.mu.Lock()
			if e.state == StateFailed {
				err := e.lastErr
				e.mu.Unlock()
				return nil, fmt.Errorf("start server %s: %w", e.cfg.Name, err)
			}
			continue
		}

		// Stopped or Failed: become the singleflight starter.
		ch := make(chan struct{})
		e.state = StateStarting
		e.startDone = ch
		e.lastErr = nil
		e.mu.Unlock()

		client, startErr := m.startChild(ctx, e.cfg)

		e.mu.Lock()
		if startErr != nil || m.isClosed() {
			if client != nil {
				_ = client.Close()
			}
			if startErr == nil {
				startErr = errors.New("child manager closed")
			}
			e.client = nil
			e.state = StateFailed
			e.lastErr = startErr
			close(ch)
			e.startDone = nil
			e.mu.Unlock()
			return nil, fmt.Errorf("start server %s: %w", e.cfg.Name, startErr)
		}

		e.client = client
		e.state = StateRunning
		e.lastErr = nil
		e.lastUsed = m.now()
		e.activeCalls++
		close(ch)
		e.startDone = nil
		e.mu.Unlock()

		m.syncResourceMetrics()
		return client, nil
	}
}

func (m *Manager) startChild(ctx context.Context, cfg config.Server) (Client, error) {
	client, err := m.factory(cfg)
	if err != nil {
		return nil, err
	}
	if err := client.Start(m.lifecycleCtx(ctx)); err != nil {
		_ = client.Close()
		return nil, err
	}
	return client, nil
}

func (m *Manager) release(e *entry, usedClient Client, err error) {
	var toClose Client

	e.mu.Lock()
	if e.activeCalls > 0 {
		e.activeCalls--
	}
	e.lastUsed = m.now()
	if err != nil && e.client == usedClient {
		e.state = StateFailed
		e.lastErr = err
		e.client = nil
		toClose = usedClient
	}
	e.mu.Unlock()

	if toClose != nil {
		_ = toClose.Close()
		m.syncResourceMetrics()
		m.logger.Warn("child transport error, isolated for respawn", "server", e.cfg.Name, "error", err)
	}
}

func (m *Manager) stopIfIdle(e *entry) {
	e.mu.Lock()
	if e.state != StateRunning || e.activeCalls > 0 || e.client == nil {
		e.mu.Unlock()
		return
	}
	c := e.client
	e.client = nil
	e.state = StateStopped
	e.mu.Unlock()

	_ = c.Close()
	m.syncResourceMetrics()
}

func (m *Manager) idleCandidates() []optimize.IdleCandidate {
	out := make([]optimize.IdleCandidate, 0, len(m.servers))
	for _, e := range m.servers {
		e.mu.Lock()
		out = append(out, optimize.IdleCandidate{
			Name:        e.cfg.Name,
			LazyLoad:    e.cfg.IsLazyLoad(),
			Running:     e.state == StateRunning,
			ActiveCalls: e.activeCalls,
			LastUsed:    e.lastUsed,
		})
		e.mu.Unlock()
	}
	return out
}

func (m *Manager) stopIdle(name string) {
	e, ok := m.servers[name]
	if !ok {
		return
	}

	e.mu.Lock()
	if e.state != StateRunning || !e.cfg.IsLazyLoad() || e.activeCalls > 0 || e.client == nil || e.lastUsed.IsZero() {
		e.mu.Unlock()
		return
	}
	if m.idleTimeout <= 0 || m.now().Sub(e.lastUsed) < m.idleTimeout {
		e.mu.Unlock()
		return
	}
	c := e.client
	e.client = nil
	e.state = StateStopped
	e.mu.Unlock()

	_ = c.Close()
	m.syncResourceMetrics()
	m.logger.Info("stopped idle child", "server", name)
}

func (m *Manager) syncResourceMetrics() {
	var running, idle int
	for _, e := range m.servers {
		e.mu.Lock()
		isRunning := e.state == StateRunning
		e.mu.Unlock()
		if isRunning {
			running++
		} else {
			idle++
		}
	}
	m.metrics.SetActiveChildren(running)
	m.metrics.SetRAMSavedBytes(uint64(optimize.EstimatedRAMSavedBytes(idle)))
}
