package observability

import (
	"sync"
	"time"
)

type childMetrics struct {
	requests   uint64
	errors     uint64
	latencySum time.Duration
	latencyMax time.Duration
}

// ChildSnapshot is a point-in-time summary for a single child server.
type ChildSnapshot struct {
	Requests   uint64        `json:"requests"`
	Errors     uint64        `json:"errors"`
	LatencySum time.Duration `json:"latency_sum"`
	LatencyMax time.Duration `json:"latency_max"`
	LatencyAvg time.Duration `json:"latency_avg"`
}

// Snapshot is a point-in-time summary of gateway metrics.
type Snapshot struct {
	ActiveChildren int                      `json:"active_children"`
	RAMSavedBytes  uint64                   `json:"ram_saved_bytes"`
	TotalRequests  uint64                   `json:"total_requests"`
	TotalErrors    uint64                   `json:"total_errors"`
	Children       map[string]ChildSnapshot `json:"children"`
	Reload         ReloadStats              `json:"reload"`
}

// Metrics tracks thread-safe per-child request, error, latency, active count, and RAM savings.
// ponytail: tracks sum/max/avg instead of full histogram; add HDR/DDSketch when P95/P99 alerting is needed.
type Metrics struct {
	mu             sync.RWMutex
	children       map[string]*childMetrics
	activeChildren int
	ramSavedBytes  uint64
	reload         ReloadStats
}

// NewMetrics creates an initialized Metrics collector.
func NewMetrics() *Metrics {
	return &Metrics{
		children: make(map[string]*childMetrics),
	}
}

// RecordRequest records one completed call to child with its duration and optional error.
func (m *Metrics) RecordRequest(child string, latency time.Duration, err error) {
	if latency < 0 {
		latency = 0
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	cm, ok := m.children[child]
	if !ok {
		cm = &childMetrics{}
		m.children[child] = cm
	}
	cm.requests++
	if err != nil {
		cm.errors++
	}
	cm.latencySum += latency
	if latency > cm.latencyMax {
		cm.latencyMax = latency
	}
}

// SetActiveChildren sets the current number of running child processes.
func (m *Metrics) SetActiveChildren(n int) {
	if n < 0 {
		n = 0
	}
	m.mu.Lock()
	m.activeChildren = n
	m.mu.Unlock()
}

// IncActiveChildren increments the active child count by 1.
func (m *Metrics) IncActiveChildren() {
	m.mu.Lock()
	m.activeChildren++
	m.mu.Unlock()
}

// DecActiveChildren decrements the active child count by 1, clamped at 0.
func (m *Metrics) DecActiveChildren() {
	m.mu.Lock()
	if m.activeChildren > 0 {
		m.activeChildren--
	}
	m.mu.Unlock()
}

// SetRAMSavedBytes sets the estimated RAM saved (in bytes) from idle/lazy children.
func (m *Metrics) SetRAMSavedBytes(bytes uint64) {
	m.mu.Lock()
	m.ramSavedBytes = bytes
	m.mu.Unlock()
}

// AddRAMSavedBytes adjusts the estimated RAM saved (in bytes), clamped at 0.
func (m *Metrics) AddRAMSavedBytes(delta int64) {
	m.mu.Lock()
	if delta >= 0 {
		m.ramSavedBytes += uint64(delta)
	} else {
		sub := uint64(-delta)
		if sub >= m.ramSavedBytes {
			m.ramSavedBytes = 0
		} else {
			m.ramSavedBytes -= sub
		}
	}
	m.mu.Unlock()
}

// Snapshot returns a race-free copy of all collected metrics.
func (m *Metrics) Snapshot() Snapshot {
	m.mu.RLock()
	defer m.mu.RUnlock()

	snap := Snapshot{
		ActiveChildren: m.activeChildren,
		RAMSavedBytes:  m.ramSavedBytes,
		Children:       make(map[string]ChildSnapshot, len(m.children)),
		Reload:         m.reload,
	}

	for name, cm := range m.children {
		var avg time.Duration
		if cm.requests > 0 {
			avg = cm.latencySum / time.Duration(cm.requests)
		}
		snap.TotalRequests += cm.requests
		snap.TotalErrors += cm.errors
		snap.Children[name] = ChildSnapshot{
			Requests:   cm.requests,
			Errors:     cm.errors,
			LatencySum: cm.latencySum,
			LatencyMax: cm.latencyMax,
			LatencyAvg: avg,
		}
	}

	return snap
}
