package optimize

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestEstimatedRAMSavedBytes(t *testing.T) {
	tests := []struct {
		name      string
		idleCount int
		want      int64
	}{
		{name: "negative", idleCount: -2, want: 0},
		{name: "zero", idleCount: 0, want: 0},
		{name: "one", idleCount: 1, want: DefaultEstimatedRAMPerChildBytes},
		{name: "three", idleCount: 3, want: 3 * DefaultEstimatedRAMPerChildBytes},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := EstimatedRAMSavedBytes(tc.idleCount); got != tc.want {
				t.Fatalf("EstimatedRAMSavedBytes(%d) = %d, want %d", tc.idleCount, got, tc.want)
			}
		})
	}
}

func TestReaperPruneOnce(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	idleTimeout := 30 * time.Second

	tests := []struct {
		name       string
		candidates []IdleCandidate
		wantStop   []string
	}{
		{
			name: "stops idle lazy child",
			candidates: []IdleCandidate{
				{Name: "a", LazyLoad: true, Running: true, ActiveCalls: 0, LastUsed: now.Add(-31 * time.Second)},
				{Name: "b", LazyLoad: true, Running: true, ActiveCalls: 0, LastUsed: now.Add(-30 * time.Second)},
			},
			wantStop: []string{"a", "b"},
		},
		{
			name: "protects in-flight child",
			candidates: []IdleCandidate{
				{Name: "inflight", LazyLoad: true, Running: true, ActiveCalls: 1, LastUsed: now.Add(-60 * time.Second)},
			},
			wantStop: nil,
		},
		{
			name: "protects non-lazy child",
			candidates: []IdleCandidate{
				{Name: "eager", LazyLoad: false, Running: true, ActiveCalls: 0, LastUsed: now.Add(-60 * time.Second)},
			},
			wantStop: nil,
		},
		{
			name: "skips recently used or stopped or zero lastUsed",
			candidates: []IdleCandidate{
				{Name: "recent", LazyLoad: true, Running: true, ActiveCalls: 0, LastUsed: now.Add(-10 * time.Second)},
				{Name: "stopped", LazyLoad: true, Running: false, ActiveCalls: 0, LastUsed: now.Add(-60 * time.Second)},
				{Name: "zero", LazyLoad: true, Running: true, ActiveCalls: 0},
			},
			wantStop: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var stopped []string
			r := NewReaper(idleTimeout, time.Second, func() []IdleCandidate {
				return tc.candidates
			}, func(name string) {
				stopped = append(stopped, name)
			})
			r.now = func() time.Time { return now }
			r.PruneOnce()

			if len(stopped) != len(tc.wantStop) {
				t.Fatalf("stopped = %v, want %v", stopped, tc.wantStop)
			}
			for i := range stopped {
				if stopped[i] != tc.wantStop[i] {
					t.Fatalf("stopped[%d] = %q, want %q", i, stopped[i], tc.wantStop[i])
				}
			}
		})
	}
}

func TestReaperLifecycle(t *testing.T) {
	var mu sync.Mutex
	var stopped []string
	done := make(chan struct{}, 1)

	r := NewReaper(20*time.Millisecond, 5*time.Millisecond, func() []IdleCandidate {
		return []IdleCandidate{
			{Name: "idle", LazyLoad: true, Running: true, ActiveCalls: 0, LastUsed: time.Now().Add(-50 * time.Millisecond)},
		}
	}, func(name string) {
		mu.Lock()
		stopped = append(stopped, name)
		mu.Unlock()
		select {
		case done <- struct{}{}:
		default:
		}
	})

	// Stop before Start is a safe no-op.
	r.Stop()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	r.Start(ctx)
	r.Start(ctx) // idempotent

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for reaper tick")
	}

	r.Stop()
	r.Stop() // idempotent

	mu.Lock()
	defer mu.Unlock()
	if len(stopped) == 0 || stopped[0] != "idle" {
		t.Fatalf("stopped = %v, want at least [idle]", stopped)
	}
}
