package observability

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"
)

func TestNewLogger(t *testing.T) {
	tests := []struct {
		level string
		want  slog.Level
	}{
		{level: "debug", want: slog.LevelDebug},
		{level: "DEBUG", want: slog.LevelDebug},
		{level: "info", want: slog.LevelInfo},
		{level: "warn", want: slog.LevelWarn},
		{level: "warning", want: slog.LevelWarn},
		{level: "error", want: slog.LevelError},
		{level: "", want: slog.LevelInfo},
		{level: "unknown", want: slog.LevelInfo},
	}

	for _, tc := range tests {
		t.Run(tc.level, func(t *testing.T) {
			logger := NewLogger(tc.level)
			if logger == nil {
				t.Fatal("NewLogger returned nil")
			}
			if !logger.Enabled(context.Background(), tc.want) {
				t.Fatalf("expected level %v to be enabled", tc.want)
			}
			if tc.want > slog.LevelDebug && logger.Enabled(context.Background(), tc.want-1) {
				t.Fatalf("expected level %v to be disabled", tc.want-1)
			}
		})
	}
}

func TestMetricsRecordAndSnapshot(t *testing.T) {
	errBoom := errors.New("boom")

	tests := []struct {
		name  string
		calls []struct {
			child   string
			latency time.Duration
			err     error
		}
		wantTotalReq uint64
		wantTotalErr uint64
		wantChildren map[string]ChildSnapshot
	}{
		{
			name:         "empty metrics",
			calls:        nil,
			wantTotalReq: 0,
			wantTotalErr: 0,
			wantChildren: map[string]ChildSnapshot{},
		},
		{
			name: "multiple children with errors and latencies",
			calls: []struct {
				child   string
				latency time.Duration
				err     error
			}{
				{child: "fs", latency: 10 * time.Millisecond, err: nil},
				{child: "fs", latency: 30 * time.Millisecond, err: errBoom},
				{child: "git", latency: 5 * time.Millisecond, err: nil},
				{child: "git", latency: -2 * time.Millisecond, err: nil},
			},
			wantTotalReq: 4,
			wantTotalErr: 1,
			wantChildren: map[string]ChildSnapshot{
				"fs": {
					Requests:   2,
					Errors:     1,
					LatencySum: 40 * time.Millisecond,
					LatencyMax: 30 * time.Millisecond,
					LatencyAvg: 20 * time.Millisecond,
				},
				"git": {
					Requests:   2,
					Errors:     0,
					LatencySum: 5 * time.Millisecond,
					LatencyMax: 5 * time.Millisecond,
					LatencyAvg: 2500 * time.Microsecond,
				},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := NewMetrics()
			for _, c := range tc.calls {
				m.RecordRequest(c.child, c.latency, c.err)
			}

			snap := m.Snapshot()
			if snap.TotalRequests != tc.wantTotalReq {
				t.Fatalf("TotalRequests = %d, want %d", snap.TotalRequests, tc.wantTotalReq)
			}
			if snap.TotalErrors != tc.wantTotalErr {
				t.Fatalf("TotalErrors = %d, want %d", snap.TotalErrors, tc.wantTotalErr)
			}
			if len(snap.Children) != len(tc.wantChildren) {
				t.Fatalf("len(Children) = %d, want %d", len(snap.Children), len(tc.wantChildren))
			}
			for name, want := range tc.wantChildren {
				got, ok := snap.Children[name]
				if !ok {
					t.Fatalf("missing child %q", name)
				}
				if got != want {
					t.Fatalf("child %q = %+v, want %+v", name, got, want)
				}
			}
		})
	}
}

func TestMetricsGauges(t *testing.T) {
	m := NewMetrics()

	m.DecActiveChildren()
	if got := m.Snapshot().ActiveChildren; got != 0 {
		t.Fatalf("ActiveChildren after clamp = %d, want 0", got)
	}

	m.IncActiveChildren()
	m.IncActiveChildren()
	m.DecActiveChildren()
	if got := m.Snapshot().ActiveChildren; got != 1 {
		t.Fatalf("ActiveChildren = %d, want 1", got)
	}

	m.SetActiveChildren(-5)
	if got := m.Snapshot().ActiveChildren; got != 0 {
		t.Fatalf("ActiveChildren after negative set = %d, want 0", got)
	}

	m.SetRAMSavedBytes(1024)
	m.AddRAMSavedBytes(512)
	m.AddRAMSavedBytes(-2000)
	if got := m.Snapshot().RAMSavedBytes; got != 0 {
		t.Fatalf("RAMSavedBytes after clamp = %d, want 0", got)
	}

	m.AddRAMSavedBytes(4096)
	if got := m.Snapshot().RAMSavedBytes; got != 4096 {
		t.Fatalf("RAMSavedBytes = %d, want 4096", got)
	}
}

func TestMetricsConcurrentRace(t *testing.T) {
	m := NewMetrics()
	const workers = 16
	const iters = 200

	var wg sync.WaitGroup
	wg.Add(workers)
	for i := range workers {
		go func(id int) {
			defer wg.Done()
			child := "child-a"
			if id%2 == 0 {
				child = "child-b"
			}
			for j := range iters {
				var err error
				if j%10 == 0 {
					err = errors.New("fail")
				}
				m.RecordRequest(child, time.Duration(j)*time.Millisecond, err)
				m.IncActiveChildren()
				m.DecActiveChildren()
				m.AddRAMSavedBytes(64)
				_ = m.Snapshot()
			}
		}(i)
	}
	wg.Wait()

	snap := m.Snapshot()
	wantTotal := uint64(workers * iters)
	if snap.TotalRequests != wantTotal {
		t.Fatalf("TotalRequests = %d, want %d", snap.TotalRequests, wantTotal)
	}
	if snap.ActiveChildren != 0 {
		t.Fatalf("ActiveChildren = %d, want 0", snap.ActiveChildren)
	}
}
