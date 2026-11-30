package observability

import (
	"sync"
	"testing"
	"time"
)

func TestRecordReload(t *testing.T) {
	type reloadCall struct {
		success                 bool
		added, updated, removed int
	}

	tests := []struct {
		name            string
		calls           []reloadCall
		wantTotal       uint64
		wantFailures    uint64
		wantAdded       uint64
		wantUpdated     uint64
		wantRemoved     uint64
		wantSuccessTime bool
		wantFailureTime bool
	}{
		{
			name: "no reloads",
		},
		{
			name:            "single success",
			calls:           []reloadCall{{true, 3, 1, 0}},
			wantTotal:       1,
			wantAdded:       3,
			wantUpdated:     1,
			wantSuccessTime: true,
		},
		{
			name:            "single failure",
			calls:           []reloadCall{{false, 0, 0, 0}},
			wantTotal:       1,
			wantFailures:    1,
			wantFailureTime: true,
		},
		{
			name: "mixed additive totals",
			calls: []reloadCall{
				{true, 2, 1, 0},
				{false, 0, 0, 1},
				{true, 5, 3, 2},
				{false, 1, 0, 4},
			},
			wantTotal:       4,
			wantFailures:    2,
			wantAdded:       8,
			wantUpdated:     4,
			wantRemoved:     7,
			wantSuccessTime: true,
			wantFailureTime: true,
		},
		{
			name: "negative counts clamped to zero",
			calls: []reloadCall{
				{true, -5, -2, -1},
			},
			wantTotal:       1,
			wantSuccessTime: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			before := time.Now().Unix()
			m := NewMetrics()
			for _, c := range tc.calls {
				m.RecordReload(c.success, c.added, c.updated, c.removed)
			}
			after := time.Now().Unix()

			got := m.ReloadStats()
			if got.Total != tc.wantTotal {
				t.Errorf("Total = %d, want %d", got.Total, tc.wantTotal)
			}
			if got.Failures != tc.wantFailures {
				t.Errorf("Failures = %d, want %d", got.Failures, tc.wantFailures)
			}
			if got.Added != tc.wantAdded {
				t.Errorf("Added = %d, want %d", got.Added, tc.wantAdded)
			}
			if got.Updated != tc.wantUpdated {
				t.Errorf("Updated = %d, want %d", got.Updated, tc.wantUpdated)
			}
			if got.Removed != tc.wantRemoved {
				t.Errorf("Removed = %d, want %d", got.Removed, tc.wantRemoved)
			}

			assertTimestamp(t, "LastSuccessUnix", got.LastSuccessUnix, before, after, tc.wantSuccessTime)
			assertTimestamp(t, "LastFailureUnix", got.LastFailureUnix, before, after, tc.wantFailureTime)

			// Snapshot must expose the same counters under the additive Reload field.
			if snapReload := m.Snapshot().Reload; snapReload != got {
				t.Errorf("Snapshot().Reload = %+v, want %+v", snapReload, got)
			}
		})
	}
}

// assertTimestamp checks that a "last" Unix timestamp is zero when not
// expected, or falls within the [before, after] window when it is.
func assertTimestamp(t *testing.T, name string, got, before, after int64, wantSet bool) {
	t.Helper()
	if !wantSet {
		if got != 0 {
			t.Errorf("%s = %d, want 0", name, got)
		}
		return
	}
	if got < before || got > after {
		t.Errorf("%s = %d, want within [%d, %d]", name, got, before, after)
	}
}

func TestRecordReloadConcurrentRace(t *testing.T) {
	m := NewMetrics()
	const workers = 16
	const iters = 200

	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(id int) {
			defer wg.Done()
			for j := 0; j < iters; j++ {
				if j%2 == 0 {
					m.RecordReload(true, 1, 0, 0)
				} else {
					m.RecordReload(false, 0, 1, 1)
				}
				_ = m.ReloadStats()
				_ = m.Snapshot()
			}
		}(i)
	}
	wg.Wait()

	got := m.ReloadStats()
	wantTotal := uint64(workers * iters)
	wantHalf := uint64(workers * iters / 2)

	if got.Total != wantTotal {
		t.Errorf("Total = %d, want %d", got.Total, wantTotal)
	}
	if got.Failures != wantHalf {
		t.Errorf("Failures = %d, want %d", got.Failures, wantHalf)
	}
	if got.Added != wantHalf {
		t.Errorf("Added = %d, want %d", got.Added, wantHalf)
	}
	if got.Updated != wantHalf {
		t.Errorf("Updated = %d, want %d", got.Updated, wantHalf)
	}
	if got.Removed != wantHalf {
		t.Errorf("Removed = %d, want %d", got.Removed, wantHalf)
	}
	if got.LastSuccessUnix == 0 || got.LastFailureUnix == 0 {
		t.Errorf("expected both timestamps to be set, got success=%d failure=%d", got.LastSuccessUnix, got.LastFailureUnix)
	}
}
