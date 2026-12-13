package pool

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fiandev/nanogate/internal/child"
	"github.com/fiandev/nanogate/internal/config"
	"github.com/fiandev/nanogate/internal/mcp"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

type fakeBackend struct {
	mu      sync.Mutex
	calls   map[string]int
	states  map[string]child.State
	fail    map[string]error
	latency map[string]time.Duration
	clock   *fakeClock
}

func newFakeBackend(clock *fakeClock) *fakeBackend {
	return &fakeBackend{
		calls:   make(map[string]int),
		states:  make(map[string]child.State),
		fail:    make(map[string]error),
		latency: make(map[string]time.Duration),
		clock:   clock,
	}
}

func (b *fakeBackend) Call(_ context.Context, server string, req mcp.Request) (mcp.Response, error) {
	b.mu.Lock()
	b.calls[server]++
	err := b.fail[server]
	lat := b.latency[server]
	b.mu.Unlock()

	if lat > 0 && b.clock != nil {
		b.clock.Advance(lat)
	}
	if err != nil {
		return mcp.Response{}, err
	}
	return mcp.Response{
		JSONRPC: mcp.JSONRPCVersion,
		ID:      req.ID,
		Result:  json.RawMessage(`{"server":"` + server + `"}`),
	}, nil
}

func (b *fakeBackend) CallStream(_ context.Context, server string, _ mcp.Request, emit func(json.RawMessage) error) error {
	b.mu.Lock()
	b.calls[server]++
	err := b.fail[server]
	lat := b.latency[server]
	b.mu.Unlock()

	if lat > 0 && b.clock != nil {
		b.clock.Advance(lat)
	}
	if err != nil {
		return err
	}
	return emit(json.RawMessage(`{"server":"` + server + `"}`))
}

func (b *fakeBackend) State(server string) (child.State, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	st, ok := b.states[server]
	return st, ok
}

func (b *fakeBackend) count(server string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.calls[server]
}

func pooledConfig(strategy string, threshold, cooldownSec int, names ...string) *config.Config {
	insts := make([]config.Instance, len(names))
	for i, n := range names {
		insts[i] = config.Instance{
			Name:     n,
			Protocol: "http",
			URL:      "http://example.invalid/" + n,
		}
	}
	return &config.Config{
		MCPServers: []config.Server{
			{
				Name:     "svc",
				Strategy: strategy,
				HealthCheck: config.HealthCheck{
					FailureThreshold: threshold,
					CooldownSeconds:  cooldownSec,
				},
				Instances: insts,
			},
		},
	}
}

func TestRoundRobinDistribution(t *testing.T) {
	clk := newFakeClock()
	be := newFakeBackend(clk)
	bal, err := NewBalancer(pooledConfig(config.StrategyRoundRobin, 1, 30, "a", "b", "c"), be, nil, WithClock(clk.Now))
	if err != nil {
		t.Fatalf("NewBalancer: %v", err)
	}

	for i := 0; i < 9; i++ {
		if _, err := bal.Call(context.Background(), "svc", mcp.Request{Method: "tools/call"}); err != nil {
			t.Fatalf("Call %d: %v", i, err)
		}
	}

	for _, id := range []string{"svc/a", "svc/b", "svc/c"} {
		if got := be.count(id); got != 3 {
			t.Fatalf("calls[%s] = %d, want 3", id, got)
		}
	}
}

func TestLeastLatencySelection(t *testing.T) {
	clk := newFakeClock()
	be := newFakeBackend(clk)
	be.latency["svc/a"] = 50 * time.Millisecond
	be.latency["svc/b"] = 5 * time.Millisecond
	be.latency["svc/c"] = 100 * time.Millisecond

	bal, err := NewBalancer(pooledConfig(config.StrategyLeastLatency, 1, 30, "a", "b", "c"), be, nil, WithClock(clk.Now))
	if err != nil {
		t.Fatalf("NewBalancer: %v", err)
	}

	// First 3 calls sample each unmeasured instance once.
	for i := 0; i < 3; i++ {
		if _, err := bal.Call(context.Background(), "svc", mcp.Request{Method: "tools/call"}); err != nil {
			t.Fatalf("warmup Call %d: %v", i, err)
		}
	}
	// Subsequent calls should consistently favor svc/b (lowest latency).
	for i := 0; i < 6; i++ {
		if _, err := bal.Call(context.Background(), "svc", mcp.Request{Method: "tools/call"}); err != nil {
			t.Fatalf("Call %d: %v", i, err)
		}
	}

	if gotB := be.count("svc/b"); gotB != 7 {
		t.Fatalf("calls[svc/b] = %d, want 7", gotB)
	}
	if gotA := be.count("svc/a"); gotA != 1 {
		t.Fatalf("calls[svc/a] = %d, want 1", gotA)
	}
}

func TestFailureEjectionAndCooldownRecovery(t *testing.T) {
	clk := newFakeClock()
	be := newFakeBackend(clk)
	be.fail["svc/a"] = errors.New("connection refused")

	bal, err := NewBalancer(pooledConfig(config.StrategyRoundRobin, 2, 10, "a", "b"), be, nil, WithClock(clk.Now))
	if err != nil {
		t.Fatalf("NewBalancer: %v", err)
	}

	// Threshold = 2: svc/a fails twice before ejection.
	_, err = bal.Call(context.Background(), "svc", mcp.Request{Method: "tools/call"}) // a (fail 1)
	if err == nil {
		t.Fatal("expected error from svc/a")
	}
	_, err = bal.Call(context.Background(), "svc", mcp.Request{Method: "tools/call"}) // b (ok)
	if err != nil {
		t.Fatalf("expected svc/b to succeed: %v", err)
	}
	_, err = bal.Call(context.Background(), "svc", mcp.Request{Method: "tools/call"}) // a (fail 2 -> ejected)
	if err == nil {
		t.Fatal("expected 2nd error from svc/a")
	}

	healthy := bal.HealthyInstances("svc")
	if len(healthy) != 1 || healthy[0] != "svc/b" {
		t.Fatalf("HealthyInstances = %v, want [svc/b]", healthy)
	}

	// Next 4 calls must go exclusively to svc/b while svc/a is in cooldown.
	callsBefore := be.count("svc/a")
	for i := 0; i < 4; i++ {
		if err := bal.CallStream(context.Background(), "svc", mcp.Request{Method: "tools/call"}, func(json.RawMessage) error { return nil }); err != nil {
			t.Fatalf("CallStream %d: %v", i, err)
		}
	}
	if got := be.count("svc/a"); got != callsBefore {
		t.Fatalf("svc/a was called during cooldown: got %d, want %d", got, callsBefore)
	}

	// Recover svc/a and advance past cooldown.
	be.mu.Lock()
	delete(be.fail, "svc/a")
	be.mu.Unlock()
	clk.Advance(11 * time.Second)

	healthy = bal.HealthyInstances("svc")
	if len(healthy) != 2 {
		t.Fatalf("HealthyInstances after cooldown = %v, want 2 instances", healthy)
	}

	// Next calls should include svc/a again and restore it.
	for i := 0; i < 2; i++ {
		if _, err := bal.Call(context.Background(), "svc", mcp.Request{Method: "tools/call"}); err != nil {
			t.Fatalf("post-recovery Call %d: %v", i, err)
		}
	}
	if be.count("svc/a") <= callsBefore {
		t.Fatal("expected svc/a to receive traffic after cooldown recovery")
	}
}

func TestAllInstancesEjectedReturnsErrNoHealthyInstances(t *testing.T) {
	clk := newFakeClock()
	be := newFakeBackend(clk)
	be.fail["svc/a"] = errors.New("down")
	be.fail["svc/b"] = errors.New("down")

	bal, err := NewBalancer(pooledConfig(config.StrategyRoundRobin, 1, 30, "a", "b"), be, nil, WithClock(clk.Now))
	if err != nil {
		t.Fatalf("NewBalancer: %v", err)
	}

	_, _ = bal.Call(context.Background(), "svc", mcp.Request{})
	_, _ = bal.Call(context.Background(), "svc", mcp.Request{})

	_, err = bal.Call(context.Background(), "svc", mcp.Request{})
	if !errors.Is(err, ErrNoHealthyInstances) {
		t.Fatalf("err = %v, want ErrNoHealthyInstances", err)
	}
}

func TestSingleInstanceBypassesEjection(t *testing.T) {
	clk := newFakeClock()
	be := newFakeBackend(clk)
	be.fail["solo"] = errors.New("transient crash")

	cfg := &config.Config{
		MCPServers: []config.Server{{Name: "solo", Protocol: "stdio", Command: "echo"}},
	}
	bal, err := NewBalancer(cfg, be, nil, WithClock(clk.Now))
	if err != nil {
		t.Fatalf("NewBalancer: %v", err)
	}

	if _, err := bal.Call(context.Background(), "solo", mcp.Request{}); err == nil {
		t.Fatal("expected first call error")
	}
	be.mu.Lock()
	delete(be.fail, "solo")
	be.mu.Unlock()

	if _, err := bal.Call(context.Background(), "solo", mcp.Request{}); err != nil {
		t.Fatalf("single instance must not be blocked by cooldown: %v", err)
	}
}

func TestCustomPluggableStrategy(t *testing.T) {
	var picked atomic.Int32
	RegisterStrategy("always_last", func() Strategy {
		return &customLastStrategy{picked: &picked}
	})

	clk := newFakeClock()
	be := newFakeBackend(clk)
	bal, err := NewBalancer(pooledConfig("always_last", 1, 30, "a", "b", "c"), be, nil, WithClock(clk.Now))
	if err != nil {
		t.Fatalf("NewBalancer: %v", err)
	}

	for i := 0; i < 4; i++ {
		if _, err := bal.Call(context.Background(), "svc", mcp.Request{}); err != nil {
			t.Fatalf("Call %d: %v", i, err)
		}
	}
	if be.count("svc/c") != 4 || picked.Load() != 4 {
		t.Fatalf("expected custom strategy to pick svc/c 4 times, got c=%d picked=%d", be.count("svc/c"), picked.Load())
	}
}

type customLastStrategy struct{ picked *atomic.Int32 }

func (s *customLastStrategy) Name() string { return "always_last" }
func (s *customLastStrategy) Select(candidates []Candidate) (Candidate, bool) {
	if len(candidates) == 0 {
		return Candidate{}, false
	}
	s.picked.Add(1)
	return candidates[len(candidates)-1], true
}

func TestActiveHealthCheckRespectsLazyLoad(t *testing.T) {
	clk := newFakeClock()
	be := newFakeBackend(clk)
	be.states["lazy/a"] = child.StateStopped
	be.states["lazy/b"] = child.StateRunning

	lazyTrue := true
	cfg := &config.Config{
		MCPServers: []config.Server{
			{
				Name:     "lazy",
				Protocol: "stdio",
				Command:  "echo",
				LazyLoad: &lazyTrue,
				HealthCheck: config.HealthCheck{
					FailureThreshold: 1,
					CooldownSeconds:  10,
					IntervalSeconds:  5,
				},
				Instances: []config.Instance{
					{Name: "a"},
					{Name: "b"},
				},
			},
		},
	}

	bal, err := NewBalancer(cfg, be, nil, WithClock(clk.Now))
	if err != nil {
		t.Fatalf("NewBalancer: %v", err)
	}

	bal.runHealthChecks(context.Background())

	// Stopped lazy instance must NOT be pinged; running instance SHOULD be pinged.
	if got := be.count("lazy/a"); got != 0 {
		t.Fatalf("stopped lazy instance was pinged %d times, want 0", got)
	}
	if got := be.count("lazy/b"); got != 1 {
		t.Fatalf("running instance was pinged %d times, want 1", got)
	}
}
