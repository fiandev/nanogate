// Package reload watches a config file and computes config diffs.
// The watcher is polling-based (stdlib only): a change is only emitted once
// the raw file hash has stayed unchanged for at least the debounce interval.
package reload

import (
	"context"
	"crypto/sha256"
	"os"
	"time"

	"github.com/fiandev/nanogate/internal/config"
)

const (
	defaultInterval = 500 * time.Millisecond
	defaultDebounce = 150 * time.Millisecond
)

// Event describes one stable change of the watched config file.
// Config is non-nil if and only if Err is nil.
type Event struct {
	Version uint64
	Path    string
	Config  *config.Config
	Err     error
}

// Option customizes a Watcher.
type Option func(*Watcher)

// WithInterval sets the polling interval (default 500ms).
func WithInterval(d time.Duration) Option {
	return func(w *Watcher) { w.interval = d }
}

// WithDebounce sets how long a raw file hash must stay unchanged before an
// event is emitted (default 150ms).
func WithDebounce(d time.Duration) Option {
	return func(w *Watcher) { w.debounce = d }
}

// WithReadFile replaces the file reader, primarily for tests.
func WithReadFile(fn func(string) ([]byte, error)) Option {
	return func(w *Watcher) { w.readFile = fn }
}

// Watcher polls a config file for content changes.
type Watcher struct {
	path     string
	interval time.Duration
	debounce time.Duration
	readFile func(string) ([]byte, error)
	version  uint64
}

// New creates a Watcher for path.
func New(path string, opts ...Option) *Watcher {
	w := &Watcher{
		path:     path,
		interval: defaultInterval,
		debounce: defaultDebounce,
	}
	for _, opt := range opts {
		opt(w)
	}
	return w
}

// Run polls until ctx is cancelled. Emissions are synchronous, so no
// goroutine outlives the context. A cancelled context returns nil.
func (w *Watcher) Run(ctx context.Context, emit func(context.Context, Event)) error {
	interval := w.interval
	if interval <= 0 {
		interval = defaultInterval
	}
	debounce := w.debounce
	if debounce < 0 {
		debounce = 0
	}
	readFile := w.readFile
	if readFile == nil {
		readFile = os.ReadFile
	}
	if emit == nil {
		emit = func(context.Context, Event) {}
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	var (
		lastHash     [sha256.Size]byte
		haveLast     bool
		pendingHash  [sha256.Size]byte
		pendingSince time.Time
	)

	// poll reads once and advances the debounce state machine.
	poll := func(now time.Time) {
		data, err := readFile(w.path)
		if err != nil {
			// Transient ENOENT (and any other unreadable state) is not an
			// event; wait for readable content before starting a new window.
			pendingSince = time.Time{}
			return
		}
		sum := sha256.Sum256(data)
		if !haveLast {
			// Establish the baseline without emitting: unchanged content is
			// not a reload.
			lastHash, haveLast = sum, true
			pendingSince = time.Time{}
			return
		}
		if sum == lastHash {
			pendingSince = time.Time{}
			return
		}
		if pendingSince.IsZero() || sum != pendingHash {
			pendingHash, pendingSince = sum, now
			return
		}
		if now.Sub(pendingSince) < debounce {
			return
		}

		// Hash has been stable for the whole debounce window: emit once.
		w.version++
		evt := Event{Version: w.version, Path: w.path}
		cfg, parseErr := config.Parse(data)
		if parseErr != nil {
			evt.Err = parseErr
		} else {
			evt.Config = cfg
		}
		lastHash, pendingSince = sum, time.Time{}
		emit(ctx, evt)
	}

	poll(time.Now())
	for {
		select {
		case <-ctx.Done():
			return nil
		case now := <-ticker.C:
			poll(now)
		}
	}
}
