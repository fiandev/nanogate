// Package northbound serves the LLM-facing side over stdio or HTTP/SSE.
package northbound

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fiandev/nanogate/internal/mcp"
	"github.com/fiandev/nanogate/internal/observability"
)

// Handler processes a single incoming JSON-RPC request.
// emit may be called zero or more times to stream intermediate JSON-RPC
// notifications/chunks before returning the final Response.
type Handler interface {
	Handle(ctx context.Context, req mcp.Request, emit func(json.RawMessage) error) (mcp.Response, error)
}

// Session is one active northbound connection that can receive server-initiated
// notifications (for example after a config reload changes tool lists).
// Notify must be bounded: on sustained contention (a full outgoing queue or a
// busy output lock) implementations drop and report an error instead of waiting
// for the client to catch up, so a reload is never stalled indefinitely.
type Session interface {
	ID() string
	Notify(mcp.Notification) error
}

// notifyBudget bounds the time Broadcast spends waiting for all sessions to
// accept a notification. A wedged session must never stall a config reload.
const notifyBudget = 25 * time.Millisecond

// Hub tracks active northbound sessions so a config reload can fan out
// list-changed notifications without dropping any connection.
type Hub struct {
	mu       sync.RWMutex
	next     uint64
	sessions map[uint64]Session
	logger   *slog.Logger
}

// NewHub creates an empty session hub. A nil logger defaults to stderr JSON
// logging so nothing is ever written to the protocol's stdout.
func NewHub(logger *slog.Logger) *Hub {
	if logger == nil {
		logger = observability.NewLogger("info")
	}
	return &Hub{
		sessions: make(map[uint64]Session),
		logger:   logger,
	}
}

// Register adds s to the hub and returns an idempotent function that removes
// it. Calling Register on a nil hub (or with a nil session) is a no-op, which
// keeps servers without a configured hub simple.
func (h *Hub) Register(s Session) func() {
	if h == nil || s == nil {
		return func() {}
	}

	h.mu.Lock()
	h.next++
	key := h.next
	h.sessions[key] = s
	h.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			h.mu.Lock()
			delete(h.sessions, key)
			h.mu.Unlock()
		})
	}
}

type notifyResult struct {
	index int
	err   error
}

// Broadcast sends n to every registered session. Sessions are snapshotted
// under the hub lock, but the lock is never held while notifying. Each
// notification is bounded by notifyBudget: slow, closed or panicking sessions
// are logged and skipped rather than blocking the caller. The returned error
// joins all per-session failures.
func (h *Hub) Broadcast(n mcp.Notification) error {
	if h == nil {
		return nil
	}
	if n.JSONRPC == "" {
		n.JSONRPC = mcp.JSONRPCVersion
	}

	h.mu.RLock()
	sessions := make([]Session, 0, len(h.sessions))
	for _, s := range h.sessions {
		sessions = append(sessions, s)
	}
	h.mu.RUnlock()

	if len(sessions) == 0 {
		return nil
	}

	// Buffered for every producer, so late results (including from sessions
	// that exceeded the budget) never leak a blocked goroutine on send.
	results := make(chan notifyResult, len(sessions))
	for i, s := range sessions {
		go func(i int, s Session) {
			var err error
			defer func() {
				if r := recover(); r != nil {
					err = fmt.Errorf("notify panic: %v", r)
				}
				results <- notifyResult{index: i, err: err}
			}()
			err = s.Notify(n)
		}(i, s)
	}

	pending := make(map[int]Session, len(sessions))
	for i, s := range sessions {
		pending[i] = s
	}

	timer := time.NewTimer(notifyBudget)
	defer timer.Stop()

	var errs []error
	for len(pending) > 0 {
		select {
		case res := <-results:
			s, ok := pending[res.index]
			if !ok {
				continue // already reported as timed out
			}
			delete(pending, res.index)
			if res.err != nil {
				err := fmt.Errorf("notify session %s: %w", s.ID(), res.err)
				h.logDrop(s.ID(), n, res.err)
				errs = append(errs, err)
			}
		case <-timer.C:
			for i, s := range pending {
				delete(pending, i)
				err := fmt.Errorf("notify timeout after %s", notifyBudget)
				h.logDrop(s.ID(), n, err)
				errs = append(errs, fmt.Errorf("notify session %s: %w", s.ID(), err))
			}
		}
	}
	return errors.Join(errs...)
}

func (h *Hub) logDrop(sessionID string, n mcp.Notification, err error) {
	h.logger.Warn("northbound notification dropped",
		"session_id", sessionID, "method", n.Method, "err", err)
}

// options holds optional server configuration shared by both transports.
type options struct {
	hub *Hub
}

// Option configures a northbound server.
type Option func(*options)

// WithHub attaches a session hub so the server can register connections for
// server-initiated notifications. Without it, servers behave as before.
func WithHub(h *Hub) Option {
	return func(o *options) {
		o.hub = h
	}
}

func applyOptions(opts ...Option) options {
	var o options
	for _, opt := range opts {
		if opt != nil {
			opt(&o)
		}
	}
	return o
}

func buildResponse(req mcp.Request, resp mcp.Response, err error) mcp.Response {
	if err != nil {
		var rpcErr *mcp.RPCError
		if !errors.As(err, &rpcErr) {
			rpcErr = mcp.NewInternalError(err.Error())
		}
		return *mcp.NewErrorResponse(req.ID, rpcErr)
	}
	if resp.JSONRPC == "" {
		resp.JSONRPC = mcp.JSONRPCVersion
	}
	if len(resp.ID) == 0 && len(req.ID) > 0 {
		resp.ID = req.ID
	}
	return resp
}

// Elicitor sends server-initiated "elicitation/create" requests to a connected
// northbound client and awaits the client's response.
type Elicitor interface {
	SessionID() string
	SupportsElicitation() bool
	Elicit(ctx context.Context, params mcp.ElicitationCreateParams) (mcp.ElicitationCreateResult, error)
}

type elicitorCtxKey struct{}

// WithElicitor attaches an Elicitor to ctx.
func WithElicitor(ctx context.Context, e Elicitor) context.Context {
	if e == nil {
		return ctx
	}
	return context.WithValue(ctx, elicitorCtxKey{}, e)
}

// ElicitorFromContext extracts the Elicitor from ctx, or nil if absent.
func ElicitorFromContext(ctx context.Context) Elicitor {
	if ctx == nil {
		return nil
	}
	e, _ := ctx.Value(elicitorCtxKey{}).(Elicitor)
	return e
}

// pendingRPC tracks server-to-client JSON-RPC requests awaiting a client response.
type pendingRPC struct {
	mu      sync.Mutex
	seq     atomic.Uint64
	waiters map[string]chan mcp.Response
}

func newPendingRPC() *pendingRPC {
	return &pendingRPC{
		waiters: make(map[string]chan mcp.Response),
	}
}

func (p *pendingRPC) nextRequest(method string, params any) (mcp.Request, string, chan mcp.Response, error) {
	rawParams, err := json.Marshal(params)
	if err != nil {
		return mcp.Request{}, "", nil, fmt.Errorf("marshal %s params: %w", method, err)
	}
	idNum := p.seq.Add(1)
	rawID, _ := json.Marshal(fmt.Sprintf("ng-elicit-%d", idNum))
	key := string(rawID)
	ch := make(chan mcp.Response, 1)

	p.mu.Lock()
	p.waiters[key] = ch
	p.mu.Unlock()

	return mcp.Request{
		JSONRPC: mcp.JSONRPCVersion,
		ID:      rawID,
		Method:  method,
		Params:  rawParams,
	}, key, ch, nil
}

func (p *pendingRPC) cancel(key string) {
	p.mu.Lock()
	delete(p.waiters, key)
	p.mu.Unlock()
}

// resolve delivers a client JSON-RPC response to its waiting goroutine.
// Returns true if a waiter matched resp.ID.
func (p *pendingRPC) resolve(resp mcp.Response) bool {
	if len(resp.ID) == 0 {
		return false
	}
	key := string(bytes.TrimSpace(resp.ID))
	p.mu.Lock()
	ch, ok := p.waiters[key]
	if ok {
		delete(p.waiters, key)
	}
	p.mu.Unlock()
	if !ok {
		return false
	}
	ch <- resp
	return true
}

func waitElicitation(ctx context.Context, p *pendingRPC, send func(mcp.Request) error, params mcp.ElicitationCreateParams) (mcp.ElicitationCreateResult, error) {
	req, key, ch, err := p.nextRequest("elicitation/create", params)
	if err != nil {
		return mcp.ElicitationCreateResult{}, err
	}
	defer p.cancel(key)

	if err := send(req); err != nil {
		return mcp.ElicitationCreateResult{}, err
	}

	select {
	case resp := <-ch:
		if resp.Error != nil {
			return mcp.ElicitationCreateResult{}, resp.Error
		}
		var res mcp.ElicitationCreateResult
		if len(resp.Result) > 0 {
			if err := json.Unmarshal(resp.Result, &res); err != nil {
				return mcp.ElicitationCreateResult{}, fmt.Errorf("unmarshal elicitation result: %w", err)
			}
		}
		return res, nil
	case <-ctx.Done():
		return mcp.ElicitationCreateResult{}, ctx.Err()
	}
}
