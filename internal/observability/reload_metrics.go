package observability

import "time"

// ReloadStats is a point-in-time summary of configuration reload events.
// It is embedded additively in Snapshot under the "reload" key.
type ReloadStats struct {
	Total           uint64 `json:"total"`
	Failures        uint64 `json:"failures"`
	Added           uint64 `json:"added"`
	Updated         uint64 `json:"updated"`
	Removed         uint64 `json:"removed"`
	LastSuccessUnix int64  `json:"last_success_unix"`
	LastFailureUnix int64  `json:"last_failure_unix"`
}

// clampReloadCount converts an int counter delta to uint64, clamping negative
// values to zero so callers can never wrap a counter via a negative argument.
func clampReloadCount(n int) uint64 {
	if n < 0 {
		return 0
	}
	return uint64(n)
}

// RecordReload records the outcome of one configuration reload. Negative
// add/update/remove counts are clamped to zero. The success flag controls
// which "last" timestamp is refreshed. No token or secret values are logged.
func (m *Metrics) RecordReload(success bool, added, updated, removed int) {
	now := time.Now().Unix()

	m.mu.Lock()
	defer m.mu.Unlock()

	m.reload.Total++
	if success {
		m.reload.LastSuccessUnix = now
	} else {
		m.reload.Failures++
		m.reload.LastFailureUnix = now
	}
	m.reload.Added += clampReloadCount(added)
	m.reload.Updated += clampReloadCount(updated)
	m.reload.Removed += clampReloadCount(removed)
}

// ReloadStats returns a race-free, consistent copy of the reload counters.
func (m *Metrics) ReloadStats() ReloadStats {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.reload
}
