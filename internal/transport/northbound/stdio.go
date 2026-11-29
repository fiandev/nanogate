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

	"github.com/fiandev/nanogate/internal/mcp"
	"github.com/fiandev/nanogate/internal/observability"
)

// StdioServer serves MCP over newline-delimited JSON-RPC (NDJSON) on stdin/stdout.
type StdioServer struct {
	r       io.Reader
	w       io.Writer
	handler Handler
	logger  *slog.Logger

	writeMu sync.Mutex
	wg      sync.WaitGroup
}

// NewStdioServer creates a StdioServer. Nil r/w/logger default to os.Stdin, os.Stdout, and stderr slog.
func NewStdioServer(r io.Reader, w io.Writer, handler Handler, logger *slog.Logger) *StdioServer {
	if r == nil {
		r = os.Stdin
	}
	if w == nil {
		w = os.Stdout
	}
	if logger == nil {
		logger = observability.NewLogger("info")
	}
	return &StdioServer{
		r:       r,
		w:       w,
		handler: handler,
		logger:  logger,
	}
}

type readLine struct {
	data []byte
	err  error
}

// Run reads NDJSON requests until EOF or ctx cancellation, then waits for in-flight handlers.
func (s *StdioServer) Run(ctx context.Context) error {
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
	line := make([]byte, len(b)+1)
	copy(line, b)
	line[len(b)] = '\n'

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	_, err := s.w.Write(line)
	return err
}
