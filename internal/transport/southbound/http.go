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
	"maps"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/fiandev/nanogate/internal/config"
	"github.com/fiandev/nanogate/internal/mcp"
)

// HTTPClient communicates with a child MCP server over Streamable HTTP (JSON / SSE).
type HTTPClient struct {
	cfg        config.Server
	logger     *slog.Logger
	httpClient *http.Client

	mu        sync.RWMutex
	sessionID string
	closed    bool
	nextID    atomic.Int64
}

// NewHTTPClient constructs an HTTPClient for cfg.
func NewHTTPClient(cfg config.Server, logger *slog.Logger) *HTTPClient {
	if logger == nil {
		logger = slog.Default()
	}
	return &HTTPClient{
		cfg:        cfg,
		logger:     logger,
		httpClient: &http.Client{},
	}
}

// Start performs the MCP initialize + notifications/initialized handshake over HTTP.
func (c *HTTPClient) Start(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.RLock()
	closed := c.closed
	c.mu.RUnlock()
	if closed {
		return ErrClientClosed
	}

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
		return fmt.Errorf("http %s initialize: %w", c.cfg.Name, err)
	}
	if resp.Error != nil {
		return fmt.Errorf("http %s initialize: %w", c.cfg.Name, resp.Error)
	}

	note := mcp.Notification{
		JSONRPC: mcp.JSONRPCVersion,
		Method:  "notifications/initialized",
	}
	if err := c.Notify(ctx, note); err != nil {
		return fmt.Errorf("http %s initialized notify: %w", c.cfg.Name, err)
	}
	return nil
}

// Call sends a JSON-RPC request via HTTP POST and returns the response from JSON or SSE.
func (c *HTTPClient) Call(ctx context.Context, req mcp.Request) (mcp.Response, error) {
	if err := ctx.Err(); err != nil {
		return mcp.Response{}, err
	}
	if req.JSONRPC == "" {
		req.JSONRPC = mcp.JSONRPCVersion
	}
	if len(bytes.TrimSpace(req.ID)) == 0 {
		req.ID = json.RawMessage(strconv.AppendInt(nil, c.nextID.Add(1), 10))
	}

	httpResp, err := c.doPost(ctx, req)
	if err != nil {
		return mcp.Response{}, err
	}
	defer httpResp.Body.Close()

	if isEventStream(httpResp.Header.Get("Content-Type")) {
		wantID := normalizeID(req.ID)
		var matched mcp.Response
		var found bool
		err := readSSE(httpResp.Body, func(data []byte) error {
			var rpcResp mcp.Response
			if err := json.Unmarshal(data, &rpcResp); err != nil {
				return fmt.Errorf("http %s decode sse response: %w", c.cfg.Name, err)
			}
			// Skip server notifications that carry no ID and no error/result.
			if len(bytes.TrimSpace(rpcResp.ID)) == 0 && rpcResp.Error == nil && len(rpcResp.Result) == 0 {
				return nil
			}
			if normalizeID(rpcResp.ID) == wantID || !found {
				matched = rpcResp
				found = true
				if normalizeID(rpcResp.ID) == wantID {
					return errStopSSE
				}
			}
			return nil
		})
		if err != nil && !errors.Is(err, errStopSSE) {
			return mcp.Response{}, err
		}
		if !found {
			return mcp.Response{}, fmt.Errorf("http %s: empty sse stream", c.cfg.Name)
		}
		return matched, nil
	}

	var rpcResp mcp.Response
	if err := json.NewDecoder(httpResp.Body).Decode(&rpcResp); err != nil {
		return mcp.Response{}, fmt.Errorf("http %s decode response: %w", c.cfg.Name, err)
	}
	return rpcResp, nil
}

// CallStream sends a JSON-RPC request and streams SSE/JSON results to emit without buffering.
func (c *HTTPClient) CallStream(ctx context.Context, req mcp.Request, emit func(json.RawMessage) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if req.JSONRPC == "" {
		req.JSONRPC = mcp.JSONRPCVersion
	}
	if len(bytes.TrimSpace(req.ID)) == 0 {
		req.ID = json.RawMessage(strconv.AppendInt(nil, c.nextID.Add(1), 10))
	}

	httpResp, err := c.doPost(ctx, req)
	if err != nil {
		return err
	}
	defer httpResp.Body.Close()

	if isEventStream(httpResp.Header.Get("Content-Type")) {
		return readSSE(httpResp.Body, func(data []byte) error {
			var rpcResp mcp.Response
			if err := json.Unmarshal(data, &rpcResp); err != nil {
				return fmt.Errorf("http %s decode sse event: %w", c.cfg.Name, err)
			}
			if rpcResp.Error != nil {
				return rpcResp.Error
			}
			if emit == nil {
				return nil
			}
			if len(rpcResp.Result) > 0 {
				return emit(rpcResp.Result)
			}
			return emit(json.RawMessage(append([]byte(nil), data...)))
		})
	}

	var rpcResp mcp.Response
	if err := json.NewDecoder(httpResp.Body).Decode(&rpcResp); err != nil {
		return fmt.Errorf("http %s decode response: %w", c.cfg.Name, err)
	}
	if rpcResp.Error != nil {
		return rpcResp.Error
	}
	if emit != nil && len(rpcResp.Result) > 0 {
		return emit(rpcResp.Result)
	}
	return nil
}

// Notify sends a JSON-RPC notification via HTTP POST.
func (c *HTTPClient) Notify(ctx context.Context, note mcp.Notification) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if note.JSONRPC == "" {
		note.JSONRPC = mcp.JSONRPCVersion
	}

	httpResp, err := c.doPost(ctx, note)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(httpResp.Body, 4096))
	_ = httpResp.Body.Close()
	return nil
}

// Close closes idle HTTP connections and marks the client closed.
func (c *HTTPClient) Close() error {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	c.httpClient.CloseIdleConnections()
	return nil
}

func (c *HTTPClient) doPost(ctx context.Context, payload any) (*http.Response, error) {
	c.mu.RLock()
	closed := c.closed
	sessionID := c.sessionID
	c.mu.RUnlock()
	if closed {
		return nil, ErrClientClosed
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("http %s marshal payload: %w", c.cfg.Name, err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.URL, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("http %s new request: %w", c.cfg.Name, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for k, rawV := range c.cfg.Headers {
		v := strings.TrimSpace(rawV)
		if strings.EqualFold(k, "Authorization") {
			if v == "" || strings.EqualFold(v, "Bearer") {
				return nil, fmt.Errorf("http %s: empty Authorization header (check configured token or env var)", c.cfg.Name)
			}
			if len(v) > len("bearer ") && strings.EqualFold(v[:len("bearer ")], "bearer ") {
				token := strings.TrimSpace(v[len("bearer "):])
				if token == "" {
					return nil, fmt.Errorf("http %s: empty Authorization header (check configured token or env var)", c.cfg.Name)
				}
				v = "Bearer " + token
			}
		}
		req.Header.Set(k, v)
	}
	if token := strings.TrimSpace(c.cfg.AuthToken); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if sessionID != "" {
		req.Header.Set("Mcp-Session-Id", sessionID)
	}
	for _, k := range slices.Sorted(maps.Keys(c.cfg.Cookies)) {
		req.AddCookie(&http.Cookie{Name: k, Value: c.cfg.Cookies[k]})
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("http %s post: %w", c.cfg.Name, err)
	}

	if sid := resp.Header.Get("Mcp-Session-Id"); sid != "" {
		c.mu.Lock()
		c.sessionID = sid
		c.mu.Unlock()
	}

	if resp.StatusCode >= http.StatusBadRequest {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		_ = resp.Body.Close()
		return nil, fmt.Errorf("http %s status %d: %s", c.cfg.Name, resp.StatusCode, strings.TrimSpace(string(snippet)))
	}

	return resp, nil
}

func isEventStream(contentType string) bool {
	if contentType == "" {
		return false
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return strings.HasPrefix(strings.ToLower(strings.TrimSpace(contentType)), "text/event-stream")
	}
	return strings.EqualFold(mediaType, "text/event-stream")
}

var errStopSSE = errors.New("stop sse")

func readSSE(r io.Reader, onEvent func([]byte) error) error {
	br := bufio.NewReader(r)
	var dataBuf bytes.Buffer
	hasData := false

	flush := func() error {
		if !hasData {
			return nil
		}
		payload := bytes.TrimSuffix(dataBuf.Bytes(), []byte{'\n'})
		dataBuf.Reset()
		hasData = false
		if len(bytes.TrimSpace(payload)) == 0 {
			return nil
		}
		return onEvent(payload)
	}

	for {
		line, err := br.ReadBytes('\n')
		trimmed := strings.TrimRight(string(line), "\r\n")

		if trimmed == "" {
			if ferr := flush(); ferr != nil {
				return ferr
			}
		} else if !strings.HasPrefix(trimmed, ":") {
			if strings.HasPrefix(trimmed, "data:") {
				val := strings.TrimPrefix(trimmed, "data:")
				val = strings.TrimPrefix(val, " ")
				dataBuf.WriteString(val)
				dataBuf.WriteByte('\n')
				hasData = true
			}
		}

		if err != nil {
			if ferr := flush(); ferr != nil {
				return ferr
			}
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}
