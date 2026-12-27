package southbound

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
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fiandev/nanogate/internal/config"
	"github.com/fiandev/nanogate/internal/mcp"
)

// ErrClientClosed is returned when a call is attempted or pending on a closed client.
var ErrClientClosed = errors.New("southbound client closed")

// StdioClient communicates with a child MCP server over stdin/stdout NDJSON.
type StdioClient struct {
	cfg    config.Server
	logger *slog.Logger
	env    []string

	mu          sync.Mutex
	started     bool
	closed      bool
	cleaned     bool
	closeErr    error
	pending     map[string]chan mcp.Response
	stdin       io.WriteCloser
	cmd         *exec.Cmd
	procCancel  context.CancelFunc
	stderrTail  []string
	stderrDone  chan struct{}
	readersDone chan struct{}
	readersLeft atomic.Int32

	writeMu sync.Mutex
	wg      sync.WaitGroup
	nextID  atomic.Int64
}

// NewStdioClient constructs a StdioClient for cfg.
func NewStdioClient(cfg config.Server, logger *slog.Logger, extraEnv ...string) *StdioClient {
	if logger == nil {
		logger = slog.Default()
	}
	return &StdioClient{
		cfg:     cfg,
		logger:  logger,
		env:     extraEnv,
		pending: make(map[string]chan mcp.Response),
	}
}

// Start spawns the child process, starts stdout/stderr readers, and performs the MCP handshake.
func (c *StdioClient) Start(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return ErrClientClosed
	}
	if c.started {
		c.mu.Unlock()
		return nil
	}

	procCtx, procCancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(procCtx, c.cfg.Command, c.cfg.Args...)
	cmd.Env = mergeEnv(baseEnv(), serverEnv(c.cfg.Env), c.env)
	prepareProcess(cmd)
	cmd.Cancel = func() error {
		return killProcessTree(cmd)
	}
	cmd.WaitDelay = 500 * time.Millisecond

	stdin, err := cmd.StdinPipe()
	if err != nil {
		c.mu.Unlock()
		procCancel()
		return fmt.Errorf("stdio %s stdin pipe: %w", c.cfg.Name, err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		c.mu.Unlock()
		procCancel()
		return fmt.Errorf("stdio %s stdout pipe: %w", c.cfg.Name, err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		c.mu.Unlock()
		procCancel()
		return fmt.Errorf("stdio %s stderr pipe: %w", c.cfg.Name, err)
	}

	if err := cmd.Start(); err != nil {
		c.mu.Unlock()
		procCancel()
		return fmt.Errorf("stdio %s start: %w", c.cfg.Name, err)
	}

	c.started = true
	c.cmd = cmd
	c.stdin = stdin
	c.procCancel = procCancel
	c.stderrTail = nil
	stderrDone := make(chan struct{})
	readersDone := make(chan struct{})
	c.stderrDone = stderrDone
	c.readersDone = readersDone
	c.readersLeft.Store(2)
	c.mu.Unlock()

	c.wg.Add(2)
	go c.readStdout(stdout, stderrDone)
	go c.readStderr(stderr, stderrDone)

	if err := c.Handshake(ctx); err != nil {
		_ = c.Close()
		return err
	}
	return nil
}

// Handshake performs the MCP initialize request and notifications/initialized notification.
func (c *StdioClient) Handshake(ctx context.Context) error {
	params, err := defaultInitializeParams()
	if err != nil {
		return err
	}
	req := mcp.Request{
		JSONRPC: mcp.JSONRPCVersion,
		ID:      json.RawMessage(strconv.AppendInt(nil, c.nextID.Add(1), 10)),
		Method:  "initialize",
		Params:  params,
	}
	resp, err := c.Call(ctx, req)
	if err != nil {
		return fmt.Errorf("stdio %s initialize: %w", c.cfg.Name, err)
	}
	if resp.Error != nil {
		return fmt.Errorf("stdio %s initialize: %w", c.cfg.Name, resp.Error)
	}

	note := mcp.Notification{
		JSONRPC: mcp.JSONRPCVersion,
		Method:  "notifications/initialized",
	}
	if err := c.Notify(ctx, note); err != nil {
		return fmt.Errorf("stdio %s initialized notify: %w", c.cfg.Name, err)
	}
	return nil
}

// Call sends a JSON-RPC request and waits for the correlated response.
func (c *StdioClient) Call(ctx context.Context, req mcp.Request) (mcp.Response, error) {
	if err := ctx.Err(); err != nil {
		return mcp.Response{}, err
	}

	if req.JSONRPC == "" {
		req.JSONRPC = mcp.JSONRPCVersion
	}
	if len(bytes.TrimSpace(req.ID)) == 0 {
		req.ID = json.RawMessage(strconv.AppendInt(nil, c.nextID.Add(1), 10))
	}
	idKey := normalizeID(req.ID)
	ch := make(chan mcp.Response, 1)

	c.mu.Lock()
	if c.closed {
		err := c.closedErrLocked()
		c.mu.Unlock()
		return mcp.Response{}, err
	}
	if !c.started {
		c.mu.Unlock()
		return mcp.Response{}, fmt.Errorf("stdio %s: client not started", c.cfg.Name)
	}
	if _, exists := c.pending[idKey]; exists {
		c.mu.Unlock()
		return mcp.Response{}, fmt.Errorf("stdio %s: duplicate request id %s", c.cfg.Name, idKey)
	}
	c.pending[idKey] = ch
	stdin := c.stdin
	c.mu.Unlock()

	if err := c.writeLine(stdin, req); err != nil {
		c.mu.Lock()
		delete(c.pending, idKey)
		c.mu.Unlock()
		return mcp.Response{}, fmt.Errorf("stdio %s write request: %w", c.cfg.Name, err)
	}

	select {
	case resp, ok := <-ch:
		if !ok {
			c.mu.Lock()
			err := c.closedErrLocked()
			c.mu.Unlock()
			return mcp.Response{}, err
		}
		return resp, nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, idKey)
		c.mu.Unlock()
		return mcp.Response{}, ctx.Err()
	}
}

// CallStream sends a JSON-RPC request and emits the response result.
func (c *StdioClient) CallStream(ctx context.Context, req mcp.Request, emit func(json.RawMessage) error) error {
	resp, err := c.Call(ctx, req)
	if err != nil {
		return err
	}
	if resp.Error != nil {
		return resp.Error
	}
	if emit != nil && len(resp.Result) > 0 {
		return emit(resp.Result)
	}
	return nil
}

// Notify sends a JSON-RPC notification without expecting a response.
func (c *StdioClient) Notify(ctx context.Context, note mcp.Notification) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if note.JSONRPC == "" {
		note.JSONRPC = mcp.JSONRPCVersion
	}

	c.mu.Lock()
	if c.closed {
		err := c.closedErrLocked()
		c.mu.Unlock()
		return err
	}
	if !c.started {
		c.mu.Unlock()
		return fmt.Errorf("stdio %s: client not started", c.cfg.Name)
	}
	stdin := c.stdin
	c.mu.Unlock()

	if err := c.writeLine(stdin, note); err != nil {
		return fmt.Errorf("stdio %s write notification: %w", c.cfg.Name, err)
	}
	return nil
}

const gracefulStopTimeout = 1 * time.Second

// Close gracefully terminates the child process (stdin EOF + SIGTERM with a
// short grace period before SIGKILL), fails any pending requests, and waits
// for reader goroutines and the process to exit.
func (c *StdioClient) Close() error {
	c.mu.Lock()
	if c.cleaned {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.cleaned = true
	if c.closeErr == nil {
		c.closeErr = ErrClientClosed
	}
	stdin := c.stdin
	cancel := c.procCancel
	cmd := c.cmd
	readersDone := c.readersDone
	c.failPendingLocked()
	c.mu.Unlock()

	var descendants []int
	if cmd != nil {
		descendants = snapshotProcessTree(cmd)
	}
	if cmd != nil {
		_ = terminateProcessTree(cmd, descendants...)
	}
	if stdin != nil {
		_ = stdin.Close()
	}
	if cmd != nil && readersDone != nil {
		timer := time.NewTimer(gracefulStopTimeout)
		select {
		case <-readersDone:
		case <-timer.C:
		}
		timer.Stop()
	}
	if cancel != nil {
		cancel()
	}
	if cmd != nil {
		_ = killProcessTree(cmd, descendants...)
	}
	c.wg.Wait()
	if cmd != nil {
		_ = cmd.Wait()
	}
	return nil
}

func (c *StdioClient) writeLine(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, '\n')

	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, err = w.Write(b)
	return err
}

func (c *StdioClient) markReaderDone() {
	if c.readersLeft.Add(-1) == 0 && c.readersDone != nil {
		close(c.readersDone)
	}
}

func (c *StdioClient) readStdout(r io.Reader, stderrDone <-chan struct{}) {
	defer c.wg.Done()
	defer c.markReaderDone()
	br := bufio.NewReader(r)

	for {
		line, err := br.ReadBytes('\n')
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			c.handleStdoutLine(trimmed)
		}
		if err != nil {
			if stderrDone != nil {
				select {
				case <-stderrDone:
				case <-time.After(50 * time.Millisecond):
				}
			}
			c.mu.Lock()
			if !c.closed {
				c.closed = true
				tail := c.stderrTailLocked()
				if errors.Is(err, io.EOF) {
					if tail != "" {
						c.closeErr = fmt.Errorf("stdio %s stdout closed: %w (stderr: %s)", c.cfg.Name, io.EOF, tail)
					} else {
						c.closeErr = fmt.Errorf("stdio %s stdout closed: %w", c.cfg.Name, io.EOF)
					}
				} else {
					if tail != "" {
						c.closeErr = fmt.Errorf("stdio %s stdout read: %w (stderr: %s)", c.cfg.Name, err, tail)
					} else {
						c.closeErr = fmt.Errorf("stdio %s stdout read: %w", c.cfg.Name, err)
					}
				}
				c.failPendingLocked()
			}
			c.mu.Unlock()
			return
		}
	}
}

func (c *StdioClient) handleStdoutLine(line []byte) {
	var resp mcp.Response
	if err := json.Unmarshal(line, &resp); err != nil {
		c.logger.Warn("invalid json from child stdout", "server", c.cfg.Name, "error", err)
		return
	}

	idKey := normalizeID(resp.ID)
	if idKey == "" || idKey == "null" {
		// Server-initiated notification or unmatched null-ID message.
		c.logger.Debug("unsolicited message from child", "server", c.cfg.Name)
		return
	}

	c.mu.Lock()
	ch, ok := c.pending[idKey]
	if ok {
		delete(c.pending, idKey)
	}
	c.mu.Unlock()

	if ok {
		ch <- resp
		close(ch)
	} else {
		c.logger.Debug("unmatched response id from child", "server", c.cfg.Name, "id", idKey)
	}
}

const maxStderrLines = 10

func (c *StdioClient) readStderr(r io.Reader, stderrDone chan<- struct{}) {
	defer c.wg.Done()
	defer c.markReaderDone()
	defer close(stderrDone)
	br := bufio.NewReader(r)
	for {
		line, err := br.ReadBytes('\n')
		msg := strings.TrimRight(string(line), "\r\n")
		if msg != "" {
			c.logger.Warn("child stderr", "server", c.cfg.Name, "line", msg)
			c.mu.Lock()
			if len(c.stderrTail) >= maxStderrLines {
				copy(c.stderrTail, c.stderrTail[1:])
				c.stderrTail[len(c.stderrTail)-1] = msg
			} else {
				c.stderrTail = append(c.stderrTail, msg)
			}
			c.mu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

func (c *StdioClient) stderrTailLocked() string {
	if len(c.stderrTail) == 0 {
		return ""
	}
	return strings.Join(c.stderrTail, " | ")
}

func (c *StdioClient) failPendingLocked() {
	for id, ch := range c.pending {
		close(ch)
		delete(c.pending, id)
	}
}

func (c *StdioClient) closedErrLocked() error {
	if c.closeErr != nil {
		return c.closeErr
	}
	return ErrClientClosed
}

func normalizeID(id json.RawMessage) string {
	return string(bytes.TrimSpace(id))
}

var allowedEnvKeys = []string{
	"PATH",
	"HOME",
	"TMPDIR",
	"USER",
	"LANG",
	"LC_ALL",
	"SSL_CERT_FILE",
	"SSL_CERT_DIR",
	"DISPLAY",
	"WAYLAND_DISPLAY",
	"XAUTHORITY",
	"XDG_RUNTIME_DIR",
	"XDG_CACHE_HOME",
	"XDG_CONFIG_HOME",
	"XDG_DATA_HOME",
	"DBUS_SESSION_BUS_ADDRESS",
	"NODE_EXTRA_CA_CERTS",
	"PLAYWRIGHT_BROWSERS_PATH",
}

func baseEnv() []string {
	var env []string
	for _, k := range allowedEnvKeys {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return env
}

func serverEnv(m map[string]string) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k, v := range m {
		if strings.TrimSpace(k) == "" || v == "" {
			continue
		}
		out = append(out, k+"="+v)
	}
	return out
}

func mergeEnv(lists ...[]string) []string {
	total := 0
	for _, l := range lists {
		total += len(l)
	}
	idx := make(map[string]int, total)
	out := make([]string, 0, total)
	add := func(list []string) {
		for _, kv := range list {
			k, _, ok := strings.Cut(kv, "=")
			if !ok {
				continue
			}
			if pos, exists := idx[k]; exists {
				out[pos] = kv
				continue
			}
			idx[k] = len(out)
			out = append(out, kv)
		}
	}
	for _, list := range lists {
		add(list)
	}
	return out
}
