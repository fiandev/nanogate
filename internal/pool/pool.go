package pool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/fiandev/nanogate/internal/child"
	"github.com/fiandev/nanogate/internal/config"
	"github.com/fiandev/nanogate/internal/mcp"
)

var (
	// ErrNoHealthyInstances is returned when all instances in a pool are ejected or draining.
	ErrNoHealthyInstances = errors.New("no healthy instances available")
	// ErrUnknownServer is returned when routing to a logical server not registered in the balancer.
	ErrUnknownServer = errors.New("unknown server")
)

// Backend dispatches MCP calls to individual child instances.
type Backend interface {
	Call(ctx context.Context, server string, req mcp.Request) (mcp.Response, error)
	CallStream(ctx context.Context, server string, req mcp.Request, emit func(json.RawMessage) error) error
	State(server string) (child.State, bool)
}

type instanceState struct {
	id           string
	cfg          config.Server
	failures     int
	ejectedUntil time.Time
	ewmaLatency  time.Duration
	samples      uint64
	activeCalls  int
	draining     bool
}

type serverPool struct {
	mu               sync.Mutex
	name             string
	strategy         Strategy
	failureThreshold int
	cooldown         time.Duration
	healthInterval   time.Duration
	lastHealthCheck  time.Time
	instances        map[string]*instanceState
	order            []string
}

// Option customizes a Balancer.
type Option func(*Balancer)

// WithClock overrides the clock used for cooldown and health check timing.
func WithClock(now func() time.Time) Option {
	return func(b *Balancer) {
		if now != nil {
			b.now = now
		}
	}
}

// Balancer routes logical server calls across pools of backend instances using
// per-server selection strategies and health-based failure ejection.
type Balancer struct {
	mu      sync.RWMutex
	pools   map[string]*serverPool
	backend Backend
	logger  *slog.Logger
	now     func() time.Time

	hcMu     sync.Mutex
	hcCancel context.CancelFunc
	hcWG     sync.WaitGroup
	hcClosed bool
}

// NewBalancer constructs a Balancer initialized with the servers in cfg.
func NewBalancer(cfg *config.Config, backend Backend, logger *slog.Logger, opts ...Option) (*Balancer, error) {
	if cfg == nil {
		return nil, errors.New("config must not be nil")
	}
	if backend == nil {
		return nil, errors.New("backend must not be nil")
	}
	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}

	b := &Balancer{
		pools:   make(map[string]*serverPool, len(cfg.MCPServers)),
		backend: backend,
		logger:  logger,
		now:     time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(b)
		}
	}

	for _, srv := range cfg.MCPServers {
		if err := b.SetServer(srv); err != nil {
			return nil, err
		}
	}
	return b, nil
}

// SetServer registers or updates a logical server's pool configuration.
// Existing instances that remain in the pool retain their health and latency state.
func (b *Balancer) SetServer(srv config.Server) error {
	if b == nil {
		return nil
	}
	strat, err := NewStrategy(srv.EffectiveStrategy())
	if err != nil {
		return fmt.Errorf("server %s: %w", srv.Name, err)
	}

	hc := srv.EffectiveHealthCheck()
	threshold := hc.FailureThreshold
	cooldown := time.Duration(hc.CooldownSeconds) * time.Second
	hcInterval := time.Duration(hc.IntervalSeconds) * time.Second

	resolved := srv.ResolvedInstances()

	b.mu.Lock()
	defer b.mu.Unlock()

	existing, ok := b.pools[srv.Name]
	if !ok {
		p := &serverPool{
			name:             srv.Name,
			strategy:         strat,
			failureThreshold: threshold,
			cooldown:         cooldown,
			healthInterval:   hcInterval,
			instances:        make(map[string]*instanceState, len(resolved)),
			order:            make([]string, 0, len(resolved)),
		}
		for _, inst := range resolved {
			p.instances[inst.Name] = &instanceState{id: inst.Name, cfg: inst}
			p.order = append(p.order, inst.Name)
		}
		b.pools[srv.Name] = p
		return nil
	}

	existing.mu.Lock()
	defer existing.mu.Unlock()

	if existing.strategy == nil || existing.strategy.Name() != strat.Name() {
		existing.strategy = strat
	}
	existing.failureThreshold = threshold
	existing.cooldown = cooldown
	existing.healthInterval = hcInterval

	nextInstances := make(map[string]*instanceState, len(resolved))
	nextOrder := make([]string, 0, len(resolved))
	for _, inst := range resolved {
		if prev, exists := existing.instances[inst.Name]; exists && !prev.draining {
			prev.cfg = inst
			nextInstances[inst.Name] = prev
		} else {
			nextInstances[inst.Name] = &instanceState{id: inst.Name, cfg: inst}
		}
		nextOrder = append(nextOrder, inst.Name)
	}
	existing.instances = nextInstances
	existing.order = nextOrder
	return nil
}

// RemoveServer removes a logical server pool.
func (b *Balancer) RemoveServer(name string) {
	if b == nil {
		return
	}
	b.mu.Lock()
	delete(b.pools, name)
	b.mu.Unlock()
}

// MarkDraining marks an instance as draining so it is excluded from future selection.
func (b *Balancer) MarkDraining(serverName, instanceID string) {
	if b == nil {
		return
	}
	p, ok := b.lookupPool(serverName)
	if !ok {
		return
	}
	p.mu.Lock()
	if inst, exists := p.instances[instanceID]; exists {
		inst.draining = true
	}
	p.mu.Unlock()
}

// Instances returns the active (non-draining) instance IDs for serverName in pool order.
func (b *Balancer) Instances(serverName string) []string {
	p, ok := b.lookupPool(serverName)
	if !ok {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]string, 0, len(p.order))
	for _, id := range p.order {
		if inst, exists := p.instances[id]; exists && !inst.draining {
			out = append(out, id)
		}
	}
	return out
}

// HealthyInstances returns the currently healthy (non-ejected, non-draining)
// instance IDs for serverName.
func (b *Balancer) HealthyInstances(serverName string) []string {
	p, ok := b.lookupPool(serverName)
	if !ok {
		return nil
	}
	now := b.now()
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]string, 0, len(p.order))
	for _, id := range p.order {
		inst, exists := p.instances[id]
		if !exists || inst.draining {
			continue
		}
		if inst.ejectedUntil.IsZero() || !now.Before(inst.ejectedUntil) {
			out = append(out, id)
		}
	}
	return out
}

// Call selects a healthy instance for logical server and forwards req.
func (b *Balancer) Call(ctx context.Context, server string, req mcp.Request) (mcp.Response, error) {
	p, ok := b.lookupPool(server)
	if !ok {
		return mcp.Response{}, fmt.Errorf("%w: %s", ErrUnknownServer, server)
	}

	instanceID, err := b.acquireInstance(p)
	if err != nil {
		return mcp.Response{}, fmt.Errorf("server %s: %w", server, err)
	}

	start := b.now()
	resp, callErr := b.backend.Call(ctx, instanceID, req)
	b.releaseInstance(p, instanceID, b.now().Sub(start), callErr)
	return resp, callErr
}

// CallStream selects a healthy instance for logical server and forwards a streaming request.
func (b *Balancer) CallStream(ctx context.Context, server string, req mcp.Request, emit func(json.RawMessage) error) error {
	p, ok := b.lookupPool(server)
	if !ok {
		return fmt.Errorf("%w: %s", ErrUnknownServer, server)
	}

	instanceID, err := b.acquireInstance(p)
	if err != nil {
		return fmt.Errorf("server %s: %w", server, err)
	}

	start := b.now()
	callErr := b.backend.CallStream(ctx, instanceID, req, emit)
	b.releaseInstance(p, instanceID, b.now().Sub(start), callErr)
	return callErr
}

// RecordSuccess marks instanceID healthy and updates its EWMA latency.
func (b *Balancer) RecordSuccess(serverName, instanceID string, latency time.Duration) {
	p, ok := b.lookupPool(serverName)
	if !ok {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if inst, exists := p.instances[instanceID]; exists {
		recordSuccessLocked(inst, latency)
	}
}

// RecordFailure increments instanceID's failure counter and ejects it if the
// pool's failure threshold is reached.
func (b *Balancer) RecordFailure(serverName, instanceID string) {
	p, ok := b.lookupPool(serverName)
	if !ok {
		return
	}
	now := b.now()
	p.mu.Lock()
	defer p.mu.Unlock()
	if inst, exists := p.instances[instanceID]; exists {
		ejected := recordFailureLocked(p, inst, now)
		if ejected {
			b.logger.Warn("ejected unhealthy instance from pool",
				"server", p.name, "instance", instanceID, "cooldown", p.cooldown)
		}
	}
}

// Start begins background periodic health checks for pools configured with
// health_check.interval_seconds > 0.
func (b *Balancer) Start(ctx context.Context) {
	if b == nil {
		return
	}
	b.hcMu.Lock()
	if b.hcClosed || b.hcCancel != nil {
		b.hcMu.Unlock()
		return
	}
	runCtx, cancel := context.WithCancel(ctx)
	b.hcCancel = cancel
	b.hcWG.Add(1)
	b.hcMu.Unlock()

	go func() {
		defer b.hcWG.Done()
		ticker := time.NewTicker(1 * time.Second)
		defer ticker.Stop()

		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				b.runHealthChecks(runCtx)
			}
		}
	}()
}

// Close stops background health checks.
func (b *Balancer) Close() error {
	if b == nil {
		return nil
	}
	b.hcMu.Lock()
	if b.hcClosed {
		b.hcMu.Unlock()
		return nil
	}
	b.hcClosed = true
	cancel := b.hcCancel
	b.hcCancel = nil
	b.hcMu.Unlock()

	if cancel != nil {
		cancel()
	}
	b.hcWG.Wait()
	return nil
}

func (b *Balancer) lookupPool(name string) (*serverPool, bool) {
	b.mu.RLock()
	p, ok := b.pools[name]
	b.mu.RUnlock()
	return p, ok
}

func (b *Balancer) acquireInstance(p *serverPool) (string, error) {
	now := b.now()

	p.mu.Lock()
	defer p.mu.Unlock()

	var active []*instanceState
	for _, id := range p.order {
		inst, ok := p.instances[id]
		if !ok || inst.draining {
			continue
		}
		active = append(active, inst)
	}

	if len(active) == 0 {
		return "", ErrNoHealthyInstances
	}

	// Single-instance servers bypass ejection so child.Manager can respawn
	// them on the next call, preserving non-pooled fault-isolation behavior.
	if len(active) == 1 {
		active[0].activeCalls++
		return active[0].id, nil
	}

	candidates := make([]Candidate, 0, len(active))
	for _, inst := range active {
		if inst.ejectedUntil.IsZero() || !now.Before(inst.ejectedUntil) {
			candidates = append(candidates, Candidate{
				ID:          inst.id,
				AvgLatency:  inst.ewmaLatency,
				Samples:     inst.samples,
				ActiveCalls: inst.activeCalls,
			})
		}
	}

	if len(candidates) == 0 {
		return "", ErrNoHealthyInstances
	}

	chosen, ok := p.strategy.Select(candidates)
	if !ok {
		return "", ErrNoHealthyInstances
	}

	if inst, exists := p.instances[chosen.ID]; exists {
		inst.activeCalls++
	}
	return chosen.ID, nil
}

func (b *Balancer) releaseInstance(p *serverPool, instanceID string, latency time.Duration, err error) {
	now := b.now()
	var ejected bool

	p.mu.Lock()
	inst, exists := p.instances[instanceID]
	if exists {
		if inst.activeCalls > 0 {
			inst.activeCalls--
		}
		if err != nil {
			ejected = recordFailureLocked(p, inst, now)
		} else {
			recordSuccessLocked(inst, latency)
		}
	}
	cooldown := p.cooldown
	serverName := p.name
	p.mu.Unlock()

	if ejected {
		b.logger.Warn("ejected unhealthy instance from pool",
			"server", serverName, "instance", instanceID, "cooldown", cooldown)
	}
}

func recordSuccessLocked(inst *instanceState, latency time.Duration) {
	if latency < 0 {
		latency = 0
	}
	inst.failures = 0
	inst.ejectedUntil = time.Time{}
	if inst.samples == 0 {
		inst.ewmaLatency = latency
	} else {
		inst.ewmaLatency = time.Duration(0.3*float64(latency) + 0.7*float64(inst.ewmaLatency))
	}
	inst.samples++
}

func recordFailureLocked(p *serverPool, inst *instanceState, now time.Time) bool {
	inst.failures++
	if inst.failures >= p.failureThreshold {
		wasHealthy := inst.ejectedUntil.IsZero() || !now.Before(inst.ejectedUntil)
		inst.ejectedUntil = now.Add(p.cooldown)
		return wasHealthy
	}
	return false
}

func (b *Balancer) runHealthChecks(ctx context.Context) {
	now := b.now()
	b.mu.RLock()
	pools := make([]*serverPool, 0, len(b.pools))
	for _, p := range b.pools {
		pools = append(pools, p)
	}
	b.mu.RUnlock()

	for _, p := range pools {
		p.mu.Lock()
		interval := p.healthInterval
		if interval <= 0 || (!p.lastHealthCheck.IsZero() && now.Sub(p.lastHealthCheck) < interval) {
			p.mu.Unlock()
			continue
		}
		p.lastHealthCheck = now

		var targets []string
		for _, id := range p.order {
			inst, ok := p.instances[id]
			if !ok || inst.draining {
				continue
			}
			st, exists := b.backend.State(id)
			if !exists {
				continue
			}
			isEjected := !inst.ejectedUntil.IsZero()
			cooldownElapsed := !now.Before(inst.ejectedUntil)
			// Respect lazy loading: never wake a stopped, healthy, lazy-loaded instance.
			if st == child.StateStopped && inst.cfg.IsLazyLoad() && !isEjected {
				continue
			}
			if st == child.StateRunning || (isEjected && cooldownElapsed) || !inst.cfg.IsLazyLoad() {
				targets = append(targets, id)
			}
		}
		p.mu.Unlock()

		timeout := interval
		if timeout > 5*time.Second {
			timeout = 5 * time.Second
		}
		for _, id := range targets {
			if ctx.Err() != nil {
				return
			}
			pingCtx, cancel := context.WithTimeout(ctx, timeout)
			start := b.now()
			_, err := b.backend.Call(pingCtx, id, mcp.Request{
				JSONRPC: mcp.JSONRPCVersion,
				ID:      json.RawMessage(`"hc"`),
				Method:  "ping",
			})
			elapsed := b.now().Sub(start)
			cancel()
			if err != nil {
				b.RecordFailure(p.name, id)
			} else {
				b.RecordSuccess(p.name, id, elapsed)
			}
		}
	}
}
