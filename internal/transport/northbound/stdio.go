package northbound

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fiandev/nanogate/internal/mcp"
	"github.com/fiandev/nanogate/internal/observability"
)

// StdioServer serves MCP over newline-delimited JSON-RPC (NDJSON) on stdin/stdout.
type StdioServer struct {
	r       io.Reader
	w       io.Writer
	handler Handler
	logger  *slog.Logger
	hub     *Hub
	id      string

	writeMu sync.Mutex
	wg      sync.WaitGroup
}

var stdioSessionSeq atomic.Uint64

// errNotifyBusy is returned when a notification cannot get the output lock
// within notifyLockBudget while an in-flight response holds it; the
// notification is dropped rather than stalling a config reload.
var errNotifyBusy = errors.New("stdio writer busy")

// notifyLockBudget bounds how long Notify retries to acquire writeMu before
// giving up. It is kept below the Hub's notifyBudget so a persistently busy
// writer surfaces a drop error before the Hub's own broadcast timeout fires.
const notifyLockBudget = notifyBudget - 5*time.Millisecond

// NewStdioServer creates a StdioServer. Nil r/w/logger default to os.Stdin, os.Stdout, and stderr slog.
// Existing call sites without options keep working; WithHub enables broadcasts.
func NewStdioServer(r io.Reader, w io.Writer, handler Handler, logger *slog.Logger, opts ...Option) *StdioServer {
	if r == nil {
		r = os.Stdin
	}
	if w == nil {
		w = os.Stdout
	}
	if logger == nil {
		logger = observability.NewLogger("info")
	}
	cfg := applyOptions(opts...)
	return &StdioServer{
		r:       r,
		w:       w,
		handler: handler,
		logger:  logger,
		hub:     cfg.hub,
		id:      fmt.Sprintf("stdio-%d", stdioSessionSeq.Add(1)),
	}
}

// ID implements Session.
func (s *StdioServer) ID() string {
	return s.id
}

// Notify implements Session. It takes the same writeMu used for responses so
// notifications can never interleave with them, but only retries for a short
// bounded budget: a transiently busy writer (e.g. a response just finishing)
// should not spuriously drop a notification, while a wedged writer must not
// stall a config reload. writeLineLocked keeps each notification a single
// NDJSON line. There is deliberately no unbounded Lock on this path.
func (s *StdioServer) Notify(n mcp.Notification) error {
	b, err := json.Marshal(n)
	if err != nil {
		return fmt.Errorf("marshal notification: %w", err)
	}
	deadline := time.Now().Add(notifyLockBudget)
	for {
		if s.writeMu.TryLock() {
			defer s.writeMu.Unlock()
			return s.writeLineLocked(b)
		}
		if !time.Now().Before(deadline) {
			return errNotifyBusy
		}
		// Yield so the response goroutine holding the lock can finish quickly;
		// this is a brief retry, not a blocking wait.
		runtime.Gosched()
	}
}

type readLine struct {
	data []byte
	err  error
}

// Run reads NDJSON requests until EOF or ctx cancellation, then waits for in-flight handlers.
func (s *StdioServer) Run(ctx context.Context) error {
	unregister := s.hub.Register(s)
	defer unregister()

	lines := make(chan readLine, 1)
	go func() {
		br := bufio.NewReader(s.r)
		for {
			b, err := br.ReadBytes('\n')
			select {
			case lines <- readLine{data: b, err: err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()

	var readErr error
loop:
	for {
		select {
		case <-ctx.Done():
			break loop
		case res := <-lines:
			trimmed := bytes.TrimSpace(res.data)
			if len(trimmed) > 0 {
				s.dispatchLine(ctx, trimmed)
			}
			if res.err != nil {
				if !errors.Is(res.err, io.EOF) {
					readErr = fmt.Errorf("stdio read: %w", res.err)
				}
				break loop
			}
		}
	}

	s.wg.Wait()
	return readErr
}

func (s *StdioServer) dispatchLine(ctx context.Context, line []byte) {
	var req mcp.Request
	if err := json.Unmarshal(line, &req); err != nil {
		resp := mcp.NewErrorResponse(nil, mcp.NewParseError(err.Error()))
		if wErr := s.writeJSON(resp); wErr != nil {
			s.logger.Error("stdio write parse error", "err", wErr)
		}
		return
	}

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()

		resp, err := s.handler.Handle(ctx, req, nil)
		if mcp.IsNotification(&req) {
			return
		}

		out := buildResponse(req, resp, err)
		if wErr := s.writeJSON(out); wErr != nil {
			s.logger.Error("stdio write response", "method", req.Method, "err", wErr)
		}
	}()
}

func (s *StdioServer) writeJSON(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("marshal json: %w", err)
	}
	return s.writeLine(b)
}

func (s *StdioServer) writeLine(b []byte) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.writeLineLocked(b)
}

// writeLineLocked writes one NDJSON line; callers must hold writeMu. It is
// shared by responses and notifications so the two can never interleave.
func (s *StdioServer) writeLineLocked(b []byte) error {
	line := make([]byte, len(b)+1)
	copy(line, b)
	line[len(b)] = '\n'

	_, err := s.w.Write(line)
	return err
}
