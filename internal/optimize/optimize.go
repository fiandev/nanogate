// Package optimize implements idle-timeout pruning and memory-savings accounting.
package optimize

import (
	"context"
	"sync"
	"time"
)

// DefaultEstimatedRAMPerChildBytes is the conservative per-process RAM
// estimate used to account for memory saved by keeping lazy children stopped.
// ponytail: fixed per-child estimate; replace with RSS sampling when OS process metrics are added.
const DefaultEstimatedRAMPerChildBytes int64 = 64 * 1024 * 1024

// EstimatedRAMSavedBytes returns the estimated RAM saved (in bytes) for idleCount stopped children.
func EstimatedRAMSavedBytes(idleCount int) int64 {
	if idleCount <= 0 {
		return 0
	}
	return int64(idleCount) * DefaultEstimatedRAMPerChildBytes
}

// IdleCandidate describes a child server's current state for idle pruning.
type IdleCandidate struct {
	Name        string
	LazyLoad    bool
	Running     bool
	ActiveCalls int
	LastUsed    time.Time
}

// Reaper periodically checks running lazy-loaded children and invokes stopFn
// when they have been idle for at least idleTimeout with zero active calls.
type Reaper struct {
	idleTimeout time.Duration
	interval    time.Duration
	listFn      func() []IdleCandidate
	stopFn      func(name string)
	now         func() time.Time

	mu      sync.Mutex
	started bool
	cancel  context.CancelFunc
	wg      sync.WaitGroup
}

// NewReaper constructs a Reaper. If interval <= 0, it defaults to half of
// idleTimeout clamped to [10ms, 30s] (or 30s if idleTimeout <= 0).
func NewReaper(
	idleTimeout time.Duration,
	interval time.Duration,
	listFn func() []IdleCandidate,
	stopFn func(name string),
) *Reaper {
	if interval <= 0 {
		if idleTimeout > 0 {
			interval = idleTimeout / 2
			if interval < 10*time.Millisecond {
				interval = 10 * time.Millisecond
			}
			if interval > 30*time.Second {
				interval = 30 * time.Second
			}
		} else {
			interval = 30 * time.Second
		}
	}
	return &Reaper{
		idleTimeout: idleTimeout,
		interval:    interval,
		listFn:      listFn,
		stopFn:      stopFn,
		now:         time.Now,
	}
}

// Start launches the background pruning loop. Calling Start on an already
// running Reaper is a no-op.
func (r *Reaper) Start(ctx context.Context) {
	if r == nil || r.idleTimeout <= 0 || r.listFn == nil || r.stopFn == nil {
		return
	}
	r.mu.Lock()
	if r.started {
		r.mu.Unlock()
		return
	}
	runCtx, cancel := context.WithCancel(ctx)
	r.cancel = cancel
	r.started = true
	r.wg.Add(1)
	r.mu.Unlock()

	go func() {
		defer r.wg.Done()
		ticker := time.NewTicker(r.interval)
		defer ticker.Stop()

		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				r.PruneOnce()
			}
		}
	}()
}

// Stop halts the background pruning loop and waits for its goroutine to exit.
// Safe to call multiple times or when never started.
func (r *Reaper) Stop() {
	if r == nil {
		return
	}
	r.mu.Lock()
	if !r.started {
		r.mu.Unlock()
		return
	}
	cancel := r.cancel
	r.cancel = nil
	r.started = false
	r.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	r.wg.Wait()
}

// PruneOnce evaluates all candidates once and stops any eligible idle child.
func (r *Reaper) PruneOnce() {
	if r == nil || r.idleTimeout <= 0 || r.listFn == nil || r.stopFn == nil {
		return
	}
	now := r.now()
	for _, c := range r.listFn() {
		if !c.Running || !c.LazyLoad || c.ActiveCalls > 0 || c.LastUsed.IsZero() {
			continue
		}
		if now.Sub(c.LastUsed) >= r.idleTimeout {
			r.stopFn(c.Name)
		}
	}
}
