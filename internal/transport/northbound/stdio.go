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
	"sync"
	"sync/atomic"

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
// without waiting for an in-flight response; the notification is dropped.
var errNotifyBusy = errors.New("stdio writer busy")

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

// Notify implements Session. It takes the same writeMu used for responses,
// but only if it is immediately available: a wedged writer must not stall a
// config reload. writeLineLocked keeps each notification a single NDJSON line.
func (s *StdioServer) Notify(n mcp.Notification) error {
	b, err := json.Marshal(n)
	if err != nil {
		return fmt.Errorf("marshal notification: %w", err)
	}
	if !s.writeMu.TryLock() {
		return errNotifyBusy
	}
	defer s.writeMu.Unlock()
	return s.writeLineLocked(b)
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
