package northbound

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fiandev/nanogate/internal/auth"
	"github.com/fiandev/nanogate/internal/mcp"
	"github.com/fiandev/nanogate/internal/observability"
)

const maxHTTPBodyBytes = 10 << 20 // 10 MiB

type sseSession struct {
	id             string
	ch             chan []byte
	done           chan struct{}
	pending        *pendingRPC
	supportsElicit atomic.Bool
	sendFn         func(context.Context, []byte) error
}

var (
	// errNotifyFull is returned when the session's notification queue is full.
	errNotifyFull = errors.New("notification queue full")
	// errSessionClosed is returned for sessions whose stream has ended.
	errSessionClosed = errors.New("session closed")
)

// ID implements Session.
func (s *sseSession) ID() string {
	return s.id
}

// SessionID implements Elicitor.
func (s *sseSession) SessionID() string {
	return s.id
}

// SupportsElicitation implements Elicitor.
func (s *sseSession) SupportsElicitation() bool {
	return s.supportsElicit.Load()
}

// Elicit implements Elicitor by pushing an "elicitation/create" request over SSE.
func (s *sseSession) Elicit(ctx context.Context, params mcp.ElicitationCreateParams) (mcp.ElicitationCreateResult, error) {
	return waitElicitation(ctx, s.pending, func(req mcp.Request) error {
		b, err := json.Marshal(req)
		if err != nil {
			return err
		}
		return s.sendFn(ctx, b)
	}, params)
}

// Notify implements Session. It never waits for the SSE writer: a full queue
// or a closed stream drops the notification with an error instead.
func (s *sseSession) Notify(n mcp.Notification) error {
	select {
	case <-s.done:
		return errSessionClosed
	default:
	}

	b, err := json.Marshal(n)
	if err != nil {
		return fmt.Errorf("marshal notification: %w", err)
	}
	select {
	case <-s.done:
		return errSessionClosed
	case s.ch <- b:
		return nil
	default:
		return errNotifyFull
	}
}

// HTTPServer serves MCP over Streamable HTTP (POST /mcp) and legacy HTTP+SSE (GET /sse, POST /message).
type HTTPServer struct {
	addr    string
	token   string
	handler Handler
	logger  *slog.Logger
	hub     *Hub

	mu           sync.RWMutex
	sessions     map[string]*sseSession
	shutdownCh   chan struct{}
	shutdownOnce sync.Once
	wg           sync.WaitGroup
}

// NewHTTPServer creates an HTTPServer. Existing call sites without options
// keep working; WithHub enables broadcasts to active SSE sessions.
func NewHTTPServer(addr, token string, handler Handler, logger *slog.Logger, opts ...Option) *HTTPServer {
	if logger == nil {
		logger = observability.NewLogger("info")
	}
	cfg := applyOptions(opts...)
	return &HTTPServer{
		addr:       addr,
		token:      token,
		handler:    handler,
		logger:     logger,
		hub:        cfg.hub,
		sessions:   make(map[string]*sseSession),
		shutdownCh: make(chan struct{}),
	}
}

// Handler returns the root http.Handler with auth.Middleware protecting MCP endpoints.
func (s *HTTPServer) Handler() http.Handler {
	authedMux := http.NewServeMux()
	authedMux.HandleFunc("POST /mcp", s.handleMCP)
	authedMux.HandleFunc("GET /sse", s.handleSSE)
	authedMux.HandleFunc("POST /message", s.handleMessage)

	root := http.NewServeMux()
	root.HandleFunc("GET /health", s.handlehealth)
	root.Handle("/", auth.Middleware(s.token, authedMux))
	return root
}

// Run starts the HTTP server and blocks until ctx is cancelled, then performs graceful shutdown.
func (s *HTTPServer) Run(ctx context.Context) error {
	srv := &http.Server{
		Addr:              s.addr,
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		s.closeShutdown()
		s.wg.Wait()
		return err
	case <-ctx.Done():
	}

	s.closeShutdown()
	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	shutErr := srv.Shutdown(shutCtx)
	s.wg.Wait()
	if shutErr != nil {
		return fmt.Errorf("http shutdown: %w", shutErr)
	}
	return nil
}

func (s *HTTPServer) closeShutdown() {
	s.shutdownOnce.Do(func() {
		close(s.shutdownCh)
	})
}

func (s *HTTPServer) handlehealth(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"status":"ok"}` + "\n"))
}

func (s *HTTPServer) handleMCP(w http.ResponseWriter, r *http.Request) {
	req, err := decodeRequest(w, r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, mcp.NewErrorResponse(nil, mcp.NewParseError(err.Error())))
		return
	}

	acceptsSSE := strings.Contains(r.Header.Get("Accept"), "text/event-stream")
	flusher, canFlush := w.(http.Flusher)

	var (
		sseStarted bool
		writeMu    sync.Mutex
		emit       func(json.RawMessage) error
	)

	if acceptsSSE {
		emit = func(msg json.RawMessage) error {
			compact, err := compactJSON(msg)
			if err != nil {
				return err
			}

			writeMu.Lock()
			defer writeMu.Unlock()

			if !sseStarted {
				w.Header().Set("Content-Type", "text/event-stream")
				w.Header().Set("Cache-Control", "no-cache")
				w.Header().Set("Connection", "keep-alive")
				w.WriteHeader(http.StatusOK)
				sseStarted = true
			}

			if _, err := fmt.Fprintf(w, "data: %s\n\n", compact); err != nil {
				return err
			}
			if canFlush {
				flusher.Flush()
			}
			return nil
		}
	}

	resp, hErr := s.handler.Handle(r.Context(), req, emit)

	writeMu.Lock()
	defer writeMu.Unlock()

	if sseStarted {
		if !mcp.IsNotification(&req) {
			out := buildResponse(req, resp, hErr)
			b, err := json.Marshal(out)
			if err == nil {
				_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
				if canFlush {
					flusher.Flush()
				}
			}
		}
		return
	}

	if mcp.IsNotification(&req) {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	out := buildResponse(req, resp, hErr)
	writeJSONResponse(w, http.StatusOK, out)
}

func (s *HTTPServer) handleSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	id, err := newSessionID()
	if err != nil {
		http.Error(w, "failed to create session", http.StatusInternalServerError)
		return
	}

	sess := &sseSession{
		id:      id,
		ch:      make(chan []byte, 64),
		done:    make(chan struct{}),
		pending: newPendingRPC(),
	}
	sess.sendFn = func(ctx context.Context, msg []byte) error {
		return s.sendSession(ctx, sess, msg)
	}

	// Register before the endpoint event is sent so a reload racing with
	// connection setup can still reach this session.
	unregister := s.hub.Register(sess)

	s.mu.Lock()
	s.sessions[id] = sess
	s.mu.Unlock()

	// Runs on client disconnect, stream write failure and server shutdown.
	defer func() {
		unregister()
		s.mu.Lock()
		delete(s.sessions, id)
		s.mu.Unlock()
		close(sess.done)
	}()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	if _, err := fmt.Fprintf(w, "event: endpoint\ndata: /message?sessionId=%s\n\n", id); err != nil {
		return
	}
	flusher.Flush()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.shutdownCh:
			return
		case msg := <-sess.ch:
			if _, err := fmt.Fprintf(w, "event: message\ndata: %s\n\n", msg); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (s *HTTPServer) handleMessage(w http.ResponseWriter, r *http.Request) {
	sessionID := r.URL.Query().Get("sessionId")
	if sessionID == "" {
		http.Error(w, "missing sessionId", http.StatusBadRequest)
		return
	}

	s.mu.RLock()
	sess, ok := s.sessions[sessionID]
	s.mu.RUnlock()
	if !ok {
		http.Error(w, "unknown sessionId", http.StatusNotFound)
		return
	}

	body := http.MaxBytesReader(w, r.Body, maxHTTPBodyBytes)
	defer body.Close()

	data, err := io.ReadAll(body)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, mcp.NewErrorResponse(nil, mcp.NewParseError(err.Error())))
		return
	}
	var req mcp.Request
	if err := json.Unmarshal(data, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, mcp.NewErrorResponse(nil, mcp.NewParseError(err.Error())))
		return
	}

	// Route responses to server-initiated requests (e.g. elicitation/create).
	if req.Method == "" && len(req.ID) > 0 {
		var resp mcp.Response
		if err := json.Unmarshal(data, &resp); err == nil {
			sess.pending.resolve(resp)
		}
		w.WriteHeader(http.StatusAccepted)
		return
	}

	if req.Method == "initialize" {
		sess.supportsElicit.Store(mcp.ClientSupportsElicitation(req.Params))
	}

	w.WriteHeader(http.StatusAccepted)

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()

		// Use a background context bounded by shutdown/session lifetime since POST /message returns 202.
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() {
			select {
			case <-sess.done:
				cancel()
			case <-s.shutdownCh:
				cancel()
			case <-ctx.Done():
			}
		}()

		emit := func(msg json.RawMessage) error {
			compact, err := compactJSON(msg)
			if err != nil {
				return err
			}
			return s.sendSession(ctx, sess, compact)
		}

		callCtx := WithElicitor(ctx, sess)
		resp, hErr := s.handler.Handle(callCtx, req, emit)
		if mcp.IsNotification(&req) {
			return
		}

		out := buildResponse(req, resp, hErr)
		b, err := json.Marshal(out)
		if err != nil {
			s.logger.Error("http sse marshal response", "method", req.Method, "err", err)
			return
		}
		if err := s.sendSession(ctx, sess, b); err != nil {
			s.logger.Debug("http sse session closed before response", "sessionId", sessionID, "err", err)
		}
	}()
}

func (s *HTTPServer) sendSession(ctx context.Context, sess *sseSession, msg []byte) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.shutdownCh:
		return errors.New("server shutting down")
	case <-sess.done:
		return errors.New("session closed")
	case sess.ch <- msg:
		return nil
	}
}

func decodeRequest(w http.ResponseWriter, r *http.Request) (mcp.Request, error) {
	body := http.MaxBytesReader(w, r.Body, maxHTTPBodyBytes)
	defer body.Close()

	data, err := io.ReadAll(body)
	if err != nil {
		return mcp.Request{}, err
	}
	var req mcp.Request
	if err := json.Unmarshal(data, &req); err != nil {
		return mcp.Request{}, err
	}
	return req, nil
}

func compactJSON(raw json.RawMessage) ([]byte, error) {
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return nil, fmt.Errorf("compact json: %w", err)
	}
	return buf.Bytes(), nil
}

func writeJSONResponse(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, resp *mcp.Response) {
	writeJSONResponse(w, status, resp)
}

func newSessionID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}
