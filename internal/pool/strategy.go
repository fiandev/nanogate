// Package pool implements backend instance pooling, load-balancing strategies,
// and health-based failure ejection for logical MCP servers.
package pool

import (
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fiandev/nanogate/internal/config"
)

// Candidate describes a healthy backend instance eligible for selection.
type Candidate struct {
	ID          string
	AvgLatency  time.Duration
	Samples     uint64
	ActiveCalls int
}

// Strategy selects one backend instance from a non-empty slice of healthy candidates.
type Strategy interface {
	Name() string
	Select(candidates []Candidate) (Candidate, bool)
}

// StrategyFactory constructs a fresh Strategy instance.
type StrategyFactory func() Strategy

var (
	strategyMu       sync.RWMutex
	strategyRegistry = map[string]StrategyFactory{
		config.StrategyRoundRobin:   func() Strategy { return &RoundRobinStrategy{} },
		config.StrategyLeastLatency: func() Strategy { return &LeastLatencyStrategy{} },
	}
)

// RegisterStrategy registers a named selection strategy factory.
func RegisterStrategy(name string, factory StrategyFactory) {
	if name == "" || factory == nil {
		return
	}
	strategyMu.Lock()
	strategyRegistry[name] = factory
	strategyMu.Unlock()
}

// NewStrategy constructs a Strategy by name. Empty name defaults to round_robin.
func NewStrategy(name string) (Strategy, error) {
	if name == "" {
		name = config.StrategyRoundRobin
	}
	strategyMu.RLock()
	factory, ok := strategyRegistry[name]
	strategyMu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("unknown pool strategy %q", name)
	}
	return factory(), nil
}

// RoundRobinStrategy distributes calls evenly across candidates in order.
type RoundRobinStrategy struct {
	counter atomic.Uint64
}

func (s *RoundRobinStrategy) Name() string { return config.StrategyRoundRobin }

func (s *RoundRobinStrategy) Select(candidates []Candidate) (Candidate, bool) {
	if len(candidates) == 0 {
		return Candidate{}, false
	}
	idx := (s.counter.Add(1) - 1) % uint64(len(candidates))
	return candidates[idx], true
}

// LeastLatencyStrategy selects the candidate with the lowest observed EWMA
// latency, exploring unmeasured candidates first and breaking ties by active
// call count and round-robin order.
type LeastLatencyStrategy struct {
	counter atomic.Uint64
}

func (s *LeastLatencyStrategy) Name() string { return config.StrategyLeastLatency }

func (s *LeastLatencyStrategy) Select(candidates []Candidate) (Candidate, bool) {
	if len(candidates) == 0 {
		return Candidate{}, false
	}

	// Explore unmeasured candidates first so cold instances get sampled.
	var unmeasured []Candidate
	for _, c := range candidates {
		if c.Samples == 0 {
			unmeasured = append(unmeasured, c)
		}
	}
	if len(unmeasured) > 0 {
		idx := (s.counter.Add(1) - 1) % uint64(len(unmeasured))
		return unmeasured[idx], true
	}

	start := int((s.counter.Add(1) - 1) % uint64(len(candidates)))
	best := candidates[start]
	for i := 1; i < len(candidates); i++ {
		c := candidates[(start+i)%len(candidates)]
		if c.AvgLatency < best.AvgLatency ||
			(c.AvgLatency == best.AvgLatency && c.ActiveCalls < best.ActiveCalls) {
			best = c
		}
	}
	return best, true
}
