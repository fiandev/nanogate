package reload

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

const (
	yamlA   = "mcp_servers:\n  - name: a\n    protocol: stdio\n    command: echo-a\n"
	yamlB   = "mcp_servers:\n  - name: b\n    protocol: stdio\n    command: echo-b\n"
	yamlC   = "mcp_servers:\n  - name: c\n    protocol: stdio\n    command: echo-c\n"
	yamlD   = "mcp_servers:\n  - name: d\n    protocol: stdio\n    command: echo-d\n"
	badYAML = ":\n  - [unclosed\n"
)

type phase struct {
	until time.Duration
	data  []byte
	err   error
}

// phasedReader returns different file contents over time, starting from the
// moment it is first called. The final phase must have a far-future until.
func phasedReader(start time.Time, phases []phase) func(string) ([]byte, error) {
	return func(string) ([]byte, error) {
		elapsed := time.Since(start)
		for _, p := range phases {
			if elapsed < p.until {
				return p.data, p.err
			}
		}
		last := phases[len(phases)-1]
		return last.data, last.err
	}
}

type watcherHandle struct {
	events   <-chan Event
	finished <-chan struct{}
	cancel   context.CancelFunc
	err      func() error
}

func (h watcherHandle) stop(t *testing.T) {
	t.Helper()
	h.cancel()
	select {
	case <-h.finished:
		if err := h.err(); err != nil {
			t.Fatalf("Run() error = %v, want nil on cancel", err)
		}
	case <-time.After(time.Second):
		t.Fatal("watcher did not stop after cancel")
	}
}

// startWatcher runs a watcher in a cancellable goroutine and registers cleanup.
func startWatcher(t *testing.T, w *Watcher) watcherHandle {
	t.Helper()
	events := make(chan Event, 256)
	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan struct{})
	var mu sync.Mutex
	var runErr error

	go func() {
		err := w.Run(ctx, func(_ context.Context, e Event) {
			select {
			case events <- e:
			default: // never block cancellation on a slow test consumer
			}
		})
		mu.Lock()
		runErr = err
		mu.Unlock()
		close(finished)
	}()

	h := watcherHandle{
		events:   events,
		finished: finished,
		cancel:   cancel,
		err: func() error {
			mu.Lock()
			defer mu.Unlock()
			return runErr
		},
	}
	t.Cleanup(func() {
		cancel()
		select {
		case <-finished:
		case <-time.After(time.Second):
			t.Error("watcher did not stop after cancel")
		}
	})
	return h
}

func waitEvents(t *testing.T, ch <-chan Event, n int, timeout time.Duration) []Event {
	t.Helper()
	got := make([]Event, 0, n)
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for len(got) < n {
		select {
		case e := <-ch:
			got = append(got, e)
		case <-timer.C:
			t.Fatalf("timed out waiting for %d events, got %d: %+v", n, len(got), got)
		}
	}
	return got
}

func assertNoMoreEvents(t *testing.T, ch <-chan Event, during time.Duration) {
	t.Helper()
	timer := time.NewTimer(during)
	defer timer.Stop()
	for {
		select {
		case e := <-ch:
			t.Fatalf("unexpected extra event: %+v", e)
		case <-timer.C:
			return
		}
	}
}

func configName(t *testing.T, e Event) string {
	t.Helper()
	if e.Err != nil {
		t.Fatalf("event %d: unexpected error: %v", e.Version, e.Err)
	}
	if e.Config == nil || len(e.Config.MCPServers) != 1 {
		t.Fatalf("event %d: config = %+v, want one server", e.Version, e.Config)
	}
	return e.Config.MCPServers[0].Name
}

// waitForConfig polls ch until an event carrying a single server named name is
// observed, returning every event consumed along the way. Unlike a fixed
// sleep, this never races the watcher's debounce window.
func waitForConfig(t *testing.T, ch <-chan Event, name string, timeout time.Duration) []Event {
	t.Helper()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.Now().Add(timeout)
	var got []Event
	for {
		select {
		case e := <-ch:
			got = append(got, e)
			if e.Err == nil && e.Config != nil && len(e.Config.MCPServers) == 1 &&
				e.Config.MCPServers[0].Name == name {
				return got
			}
		case <-ticker.C:
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for config %q; saw %+v", name, got)
			}
		}
	}
}

func TestWatcherRapidEditsEmitsOnlyStableContent(t *testing.T) {
	start := time.Now()
	read := phasedReader(start, []phase{
		{until: 20 * time.Millisecond, data: []byte(yamlA)},
		{until: 30 * time.Millisecond, data: []byte(yamlB)},
		{until: 40 * time.Millisecond, data: []byte(yamlC)},
		{until: time.Hour, data: []byte(yamlD)},
	})
	h := startWatcher(t, New("config.yaml", WithInterval(time.Millisecond), WithDebounce(60*time.Millisecond), WithReadFile(read)))

	events := waitEvents(t, h.events, 1, 2*time.Second)
	if configName(t, events[0]) != "d" {
		t.Fatalf("event = %+v, want server d only", events[0])
	}
	if events[0].Version != 1 || events[0].Path != "config.yaml" {
		t.Fatalf("event = %+v, want version 1 and path config.yaml", events[0])
	}
	assertNoMoreEvents(t, h.events, 120*time.Millisecond)
	h.stop(t)
}

func TestWatcherAtomicRenameGap(t *testing.T) {
	start := time.Now()
	read := phasedReader(start, []phase{
		{until: 15 * time.Millisecond, data: []byte(yamlA)},
		{until: 30 * time.Millisecond, err: fs.ErrNotExist},
		{until: time.Hour, data: []byte(yamlB)},
	})
	h := startWatcher(t, New("config.yaml", WithInterval(time.Millisecond), WithDebounce(30*time.Millisecond), WithReadFile(read)))

	events := waitEvents(t, h.events, 1, 2*time.Second)
	if configName(t, events[0]) != "b" {
		t.Fatalf("event = %+v, want server b", events[0])
	}
	assertNoMoreEvents(t, h.events, 100*time.Millisecond)
	h.stop(t)
}

func TestWatcherPartialWrite(t *testing.T) {
	partial := []byte("mcp_servers:\n  - name: b\n    protocol: stdio\n")
	start := time.Now()
	read := phasedReader(start, []phase{
		{until: 15 * time.Millisecond, data: []byte(yamlA)},
		{until: 25 * time.Millisecond, data: partial},
		{until: time.Hour, data: []byte(yamlB)},
	})
	h := startWatcher(t, New("config.yaml", WithInterval(time.Millisecond), WithDebounce(40*time.Millisecond), WithReadFile(read)))

	events := waitEvents(t, h.events, 1, 2*time.Second)
	if configName(t, events[0]) != "b" {
		t.Fatalf("event = %+v, want server b (partial write must not emit)", events[0])
	}
	assertNoMoreEvents(t, h.events, 100*time.Millisecond)
	h.stop(t)
}

func TestWatcherInvalidThenFixed(t *testing.T) {
	start := time.Now()
	read := phasedReader(start, []phase{
		{until: 15 * time.Millisecond, data: []byte(yamlA)},
		{until: 150 * time.Millisecond, data: []byte(badYAML)},
		{until: time.Hour, data: []byte(yamlB)},
	})
	h := startWatcher(t, New("config.yaml", WithInterval(time.Millisecond), WithDebounce(40*time.Millisecond), WithReadFile(read)))

	events := waitEvents(t, h.events, 2, 3*time.Second)
	if events[0].Version != 1 || events[1].Version != 2 {
		t.Fatalf("versions = %d, %d, want 1, 2", events[0].Version, events[1].Version)
	}
	if events[0].Err == nil || events[0].Config != nil {
		t.Fatalf("first event = %+v, want error and nil config", events[0])
	}
	if events[1].Err != nil || configName(t, events[1]) != "b" {
		t.Fatalf("second event = %+v, want valid config b", events[1])
	}
	assertNoMoreEvents(t, h.events, 100*time.Millisecond)
	h.stop(t)
}

func TestWatcherMonotonicVersions(t *testing.T) {
	start := time.Now()
	read := phasedReader(start, []phase{
		{until: 60 * time.Millisecond, data: []byte(yamlA)},
		{until: 140 * time.Millisecond, data: []byte(yamlB)},
		{until: 220 * time.Millisecond, data: []byte(yamlC)},
		{until: time.Hour, data: []byte(yamlD)},
	})
	h := startWatcher(t, New("config.yaml", WithInterval(time.Millisecond), WithDebounce(30*time.Millisecond), WithReadFile(read)))

	events := waitEvents(t, h.events, 3, 3*time.Second)
	wantNames := []string{"b", "c", "d"}
	for i, e := range events {
		if e.Version != uint64(i+1) {
			t.Fatalf("event %d version = %d, want %d", i, e.Version, i+1)
		}
		if got := configName(t, e); got != wantNames[i] {
			t.Fatalf("event %d server = %q, want %q", i, got, wantNames[i])
		}
	}
	h.stop(t)
}

func TestWatcherContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	w := New("config.yaml", WithInterval(time.Millisecond), WithReadFile(func(string) ([]byte, error) { return []byte(yamlA), nil }))
	events := make(chan Event, 8)
	finished := make(chan error, 1)
	go func() {
		finished <- w.Run(ctx, func(_ context.Context, e Event) { events <- e })
	}()

	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case err := <-finished:
		if err != nil {
			t.Fatalf("Run() error = %v, want nil on cancel", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Run() did not return after cancel")
	}
	select {
	case e := <-events:
		t.Fatalf("unexpected event for unchanged content: %+v", e)
	default:
	}
}

func TestWatcherConcurrentRace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nanogate.yaml")
	if err := os.WriteFile(path, []byte(yamlA), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	h := startWatcher(t, New(path, WithInterval(time.Millisecond), WithDebounce(5*time.Millisecond)))

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			payload := yamlB
			if i%2 == 0 {
				payload = yamlA
			}
			for j := 0; j < 40; j++ {
				if err := os.WriteFile(path, []byte(payload), 0o600); err != nil {
					t.Errorf("write config: %v", err)
					return
				}
				time.Sleep(time.Millisecond)
			}
		}(i)
	}
	wg.Wait()

	// The last concurrent writer is nondeterministic: it leaves either yamlA
	// (the initial baseline) or yamlB on disk. A transition that starts and
	// ends at the baseline inside one debounce window (A -> B -> A) is a no
	// net change from the last published state, so the watcher emitting
	// nothing for it is correct. Writing yamlC guarantees a stable change
	// from both the baseline and any content already emitted, so the watcher
	// must publish a config named "c".
	if err := os.WriteFile(path, []byte(yamlC), 0o600); err != nil {
		t.Fatalf("write settle config: %v", err)
	}

	// Bounded polling wait instead of a fixed sleep: the debounce window must
	// elapse after the settle write before the event can appear.
	events := waitForConfig(t, h.events, "c", 2*time.Second)
	h.stop(t)

	var last uint64
	seen := 0
	for {
		select {
		case e := <-h.events:
			events = append(events, e)
		default:
			for _, e := range events {
				seen++
				if e.Version != last+1 {
					t.Fatalf("version = %d, want %d", e.Version, last+1)
				}
				last = e.Version
				if e.Path != path {
					t.Fatalf("Path = %q, want %q", e.Path, path)
				}
			}
			if seen == 0 {
				t.Fatal("no events emitted during concurrent writes")
			}
			return
		}
	}
}
