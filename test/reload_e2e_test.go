package test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fiandev/nanogate/internal/child"
	"github.com/fiandev/nanogate/internal/config"
	"github.com/fiandev/nanogate/internal/gateway"
	"github.com/fiandev/nanogate/internal/mcp"
	"github.com/fiandev/nanogate/internal/observability"
	"gopkg.in/yaml.v3"
)

const (
	reloadToken        = "reload-secret"
	reloadWaitTimeout  = 5 * time.Second
	reloadPollInterval = 10 * time.Millisecond
	watchInterval      = 25 * time.Millisecond
	watchDebounce      = 10 * time.Millisecond
)

// reloadHarness owns a gateway with config watching enabled. The watched file
// is created before Run starts so the watcher's baseline is the initial config.
type reloadHarness struct {
	baseConfig *config.Config
	configPath string
	baseURL    string
	gw         *gateway.Gateway
}

func startReloadGateway(t *testing.T, cfg *config.Config) *reloadHarness {
	t.Helper()
	// yaml.Marshal encodes nil maps as `{}` and config.Parse decodes them as
	// empty maps. Normalize up front so an unchanged server really compares
	// equal after a config round-trip (and is not needlessly re-probed).
	for i := range cfg.MCPServers {
		if cfg.MCPServers[i].Env == nil {
			cfg.MCPServers[i].Env = map[string]string{}
		}
		if cfg.MCPServers[i].Headers == nil {
			cfg.MCPServers[i].Headers = map[string]string{}
		}
		if cfg.MCPServers[i].Cookies == nil {
			cfg.MCPServers[i].Cookies = map[string]string{}
		}
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("validate initial config: %v", err)
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "nanogate.yaml")
	writeConfigFile(t, path, cfg)

	gw, err := gateway.NewWithOptions(cfg, testLogger(),
		gateway.WithConfigWatch(path, watchInterval, watchDebounce))
	if err != nil {
		t.Fatalf("gateway.NewWithOptions: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	runDone := make(chan error, 1)
	go func() { runDone <- gw.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-runDone:
			if err != nil {
				t.Errorf("gateway.Run exited with error: %v", err)
			}
		case <-time.After(reloadWaitTimeout):
			t.Error("gateway.Run did not exit after cancel")
		}
	})

	h := &reloadHarness{
		baseConfig: cfg,
		configPath: path,
		baseURL:    "http://" + cfg.Gateway.Listen,
		gw:         gw,
	}
	waitUntil(t, "gateway health endpoint", func() bool {
		resp, err := http.Get(h.baseURL + "/health")
		if err != nil {
			return false
		}
		_ = resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	})
	return h
}

// configWith returns a fresh config with the same (non-reloadable) gateway
// settings and the given servers. Copying the server slice avoids aliasing the
// slice retained by the running gateway.
func (h *reloadHarness) configWith(servers ...config.Server) *config.Config {
	cfg := *h.baseConfig
	cfg.MCPServers = append([]config.Server(nil), servers...)
	return &cfg
}

func (h *reloadHarness) writeConfig(t *testing.T, cfg *config.Config) {
	t.Helper()
	writeConfigFile(t, h.configPath, cfg)
}

func (h *reloadHarness) writeAtomicConfig(t *testing.T, cfg *config.Config) {
	t.Helper()
	tmp := h.configPath + ".tmp"
	writeConfigFile(t, tmp, cfg)
	if err := os.Rename(tmp, h.configPath); err != nil {
		t.Fatalf("rename config: %v", err)
	}
}

func (h *reloadHarness) writeRaw(t *testing.T, contents string) {
	t.Helper()
	if err := os.WriteFile(h.configPath, []byte(contents), 0o600); err != nil {
		t.Fatalf("write raw config: %v", err)
	}
}

func yamlBytes(t *testing.T, cfg *config.Config) []byte {
	t.Helper()
	data, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal config yaml: %v", err)
	}
	return data
}

func writeConfigFile(t *testing.T, path string, cfg *config.Config) {
	t.Helper()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("validate config: %v", err)
	}
	if err := os.WriteFile(path, yamlBytes(t, cfg), 0o600); err != nil {
		t.Fatalf("write config %s: %v", path, err)
	}
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	if cond() {
		return
	}
	ticker := time.NewTicker(reloadPollInterval)
	defer ticker.Stop()
	timeout := time.NewTimer(reloadWaitTimeout)
	defer timeout.Stop()
	for {
		select {
		case <-ticker.C:
			if cond() {
				return
			}
		case <-timeout.C:
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func waitForStats(t *testing.T, gw *gateway.Gateway, what string, want func(observability.ReloadStats) bool) {
	t.Helper()
	lastLog := time.Time{}
	waitUntil(t, what, func() bool {
		stats := gw.Metrics().ReloadStats()
		if want(stats) {
			return true
		}
		if time.Since(lastLog) >= time.Second {
			t.Logf("waiting for %s: reload stats = %+v", what, stats)
			lastLog = time.Now()
		}
		return false
	})
}

func reloadHTTPConfig(addr string, servers ...config.Server) *config.Config {
	return &config.Config{
		Gateway: config.Gateway{
			Protocol:  "http",
			Listen:    addr,
			AuthToken: reloadToken,
		},
		MCPServers: append([]config.Server(nil), servers...),
	}
}

// reloadSession is a legacy HTTP+SSE northbound session. Responses to
// POST /message, streamed tool results and list-change notifications all
// arrive on the same stream; the reader demultiplexes them by JSON-RPC id.
type reloadSession struct {
	t         *testing.T
	baseURL   string
	endpoint  string
	sessionID string

	ctx    context.Context
	client *http.Client
	nextID atomic.Int64

	mu            sync.Mutex
	pending       []mcp.Response
	notifications map[string]int
	streamResult  json.RawMessage // last streamed tool result awaiting its final response
	streamErr     error

	responses chan mcp.Response
	done      chan struct{}
}

func (h *reloadHarness) openSession(t *testing.T) *reloadSession {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.baseURL+"/sse", nil)
	if err != nil {
		cancel()
		t.Fatalf("new SSE request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+reloadToken)

	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		cancel()
		t.Fatalf("open SSE stream: %v", err)
	}
	t.Cleanup(func() {
		cancel()
		_ = resp.Body.Close()
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /sse status = %d, want 200", resp.StatusCode)
	}

	br := bufio.NewReader(resp.Body)
	var endpoint string
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("read SSE endpoint event: %v", err)
		}
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "data: /message?sessionId=") {
			endpoint = strings.TrimPrefix(line, "data: ")
			break
		}
	}
	sessionID := strings.TrimPrefix(endpoint, "/message?sessionId=")

	s := &reloadSession{
		t:             t,
		baseURL:       h.baseURL,
		endpoint:      endpoint,
		sessionID:     sessionID,
		ctx:           ctx,
		client:        client,
		notifications: make(map[string]int),
		responses:     make(chan mcp.Response, 32),
		done:          make(chan struct{}),
	}
	go s.read(br)
	return s
}

func (s *reloadSession) setStreamErr(err error) {
	s.mu.Lock()
	if s.streamErr == nil {
		s.streamErr = err
	}
	s.mu.Unlock()
}

func (s *reloadSession) streamError() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.streamErr
}

func (s *reloadSession) read(br *bufio.Reader) {
	defer close(s.done)
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			s.setStreamErr(fmt.Errorf("read SSE stream: %w", err))
			return
		}
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		data := []byte(strings.TrimPrefix(line, "data: "))
		var envelope struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.Unmarshal(data, &envelope); err != nil {
			s.setStreamErr(fmt.Errorf("decode SSE message %q: %w", line, err))
			return
		}
		if len(bytes.TrimSpace(envelope.ID)) > 0 {
			var resp mcp.Response
			if err := json.Unmarshal(data, &resp); err != nil {
				s.setStreamErr(fmt.Errorf("decode SSE response %q: %w", line, err))
				return
			}
			// POST /message always streams execution results via emit and
			// follows them with an empty final response. Reattach the streamed
			// payload so callers see the actual tools/call result.
			s.mu.Lock()
			if isEmptyResult(resp.Result) && len(s.streamResult) > 0 {
				resp.Result, s.streamResult = s.streamResult, nil
			}
			s.mu.Unlock()
			select {
			case s.responses <- resp:
			case <-s.ctx.Done():
				return
			}
			continue
		}
		if envelope.Method != "" {
			s.mu.Lock()
			s.notifications[envelope.Method]++
			s.mu.Unlock()
			continue
		}
		s.mu.Lock()
		s.streamResult = append(json.RawMessage(nil), data...)
		s.mu.Unlock()
	}
}

func isEmptyResult(raw json.RawMessage) bool {
	trimmed := string(bytes.TrimSpace(raw))
	return trimmed == "" || trimmed == "{}" || trimmed == "null"
}

func (s *reloadSession) call(req mcp.Request) (mcp.Response, error) {
	if len(req.ID) == 0 {
		req.ID = json.RawMessage(strconv.FormatInt(s.nextID.Add(1), 10))
	}
	body, err := json.Marshal(req)
	if err != nil {
		return mcp.Response{}, fmt.Errorf("marshal request: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(s.ctx, http.MethodPost, s.baseURL+s.endpoint, bytes.NewReader(body))
	if err != nil {
		return mcp.Response{}, fmt.Errorf("new /message request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+reloadToken)

	httpResp, err := s.client.Do(httpReq)
	if err != nil {
		return mcp.Response{}, fmt.Errorf("post /message: %w", err)
	}
	_, _ = io.Copy(io.Discard, httpResp.Body)
	_ = httpResp.Body.Close()
	if httpResp.StatusCode != http.StatusAccepted {
		return mcp.Response{}, fmt.Errorf("post /message status = %d, want 202 (session %s)", httpResp.StatusCode, s.sessionID)
	}

	wantID := string(req.ID)
	timer := time.NewTimer(reloadWaitTimeout)
	defer timer.Stop()
	for {
		s.mu.Lock()
		for i, pending := range s.pending {
			if string(pending.ID) == wantID {
				out := pending
				s.pending = append(s.pending[:i], s.pending[i+1:]...)
				s.mu.Unlock()
				return out, nil
			}
		}
		s.mu.Unlock()

		select {
		case resp := <-s.responses:
			if string(resp.ID) == wantID {
				return resp, nil
			}
			s.mu.Lock()
			s.pending = append(s.pending, resp)
			s.mu.Unlock()
		case <-s.done:
			return mcp.Response{}, fmt.Errorf("SSE session %s disconnected: %v", s.sessionID, s.streamError())
		case <-timer.C:
			return mcp.Response{}, fmt.Errorf("timed out waiting for response %s on session %s", wantID, s.sessionID)
		}
	}
}

func (s *reloadSession) mustCall(t *testing.T, req mcp.Request) mcp.Response {
	t.Helper()
	resp, err := s.call(req)
	if err != nil {
		t.Fatalf("session %s call %s: %v", s.sessionID, req.Method, err)
	}
	if resp.Error != nil {
		t.Fatalf("session %s call %s returned rpc error: %v", s.sessionID, req.Method, resp.Error)
	}
	return resp
}

func (s *reloadSession) listTools(t *testing.T) map[string]bool {
	t.Helper()
	resp := s.mustCall(t, mcp.Request{JSONRPC: mcp.JSONRPCVersion, Method: "tools/list"})
	var result mcp.ListToolsResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("decode tools/list: %v (raw=%s)", err, resp.Result)
	}
	out := make(map[string]bool, len(result.Tools))
	for _, tool := range result.Tools {
		if strings.HasPrefix(tool.Name, "nanogate_") {
			continue
		}
		out[tool.Name] = true
	}
	return out
}

func (s *reloadSession) callTool(t *testing.T, name, arguments string) string {
	t.Helper()
	resp := s.mustCall(t, mcp.Request{
		JSONRPC: mcp.JSONRPCVersion,
		Method:  "tools/call",
		Params:  json.RawMessage(fmt.Sprintf(`{"name":%q,"arguments":%s}`, name, arguments)),
	})
	var result mcp.CallToolResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("decode tools/call result: %v (raw=%s)", err, resp.Result)
	}
	if len(result.Content) == 0 {
		t.Fatalf("tools/call %s returned no content: %+v", name, result)
	}
	return result.Content[0].Text
}

func (s *reloadSession) notificationsFor(method string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.notifications[method]
}

func (s *reloadSession) assertAlive(t *testing.T) {
	t.Helper()
	select {
	case <-s.done:
		t.Fatalf("SSE session %s was disconnected: %v", s.sessionID, s.streamError())
	default:
	}
}

// waitForTools polls tools/list on the same session until the exposed names
// match want exactly.
func (s *reloadSession) waitForTools(t *testing.T, want map[string]bool) {
	t.Helper()
	waitUntil(t, fmt.Sprintf("tools/list %v on session %s", want, s.sessionID), func() bool {
		return maps.Equal(s.listTools(t), want)
	})
}

// slowMCPChild is an HTTP downstream that blocks tools/call until released.
// Its list/handshake methods respond immediately so startup probing succeeds.
type slowMCPChild struct {
	server      *httptest.Server
	started     chan struct{}
	release     chan struct{}
	startOnce   sync.Once
	releaseOnce sync.Once
}

func newSlowMCPChild(t *testing.T, name string) *slowMCPChild {
	t.Helper()
	c := &slowMCPChild{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	c.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req mcp.Request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if mcp.IsNotification(&req) {
			w.WriteHeader(http.StatusAccepted)
			return
		}

		var result any
		switch req.Method {
		case "initialize":
			result = mcp.InitializeResult{
				ProtocolVersion: mcp.JSONRPCVersion,
				Capabilities:    mcp.ServerCapabilities{Tools: &mcp.ToolsCapability{}},
				ServerInfo:      mcp.Implementation{Name: name, Version: "0.1.0"},
			}
		case "tools/list":
			result = mcp.ListToolsResult{Tools: []mcp.Tool{{Name: "echo", InputSchema: json.RawMessage(`{"type":"object"}`)}}}
		case "resources/list":
			result = mcp.ListResourcesResult{}
		case "prompts/list":
			result = mcp.ListPromptsResult{}
		case "tools/call":
			c.startOnce.Do(func() { close(c.started) })
			select {
			case <-c.release:
			case <-r.Context().Done():
				return
			}
			var params mcp.CallToolParams
			_ = json.Unmarshal(req.Params, &params)
			result = mcp.CallToolResult{Content: []mcp.Content{{
				Type: "text", Text: name + ":" + params.Name + ":slow-done",
			}}}
		default:
			resp := mcp.NewErrorResponse(req.ID, mcp.NewMethodNotFound(req.Method))
			writeSlowResponse(w, resp)
			return
		}
		resp, err := mcp.NewResponse(req.ID, result)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeSlowResponse(w, resp)
	}))
	t.Cleanup(func() {
		c.unblock()
		c.server.Close()
	})
	return c
}

func writeSlowResponse(w http.ResponseWriter, resp *mcp.Response) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func (c *slowMCPChild) unblock() {
	c.releaseOnce.Do(func() { close(c.release) })
}

// TestReloadSessionSurvivesAddition adds a server via a config rewrite and
// verifies an already-connected SSE session sees and calls its tools.
func TestReloadSessionSurvivesAddition(t *testing.T) {
	dir := t.TempDir()
	markerA := filepath.Join(dir, "alpha.spawns")
	markerB := filepath.Join(dir, "beta.spawns")
	addr := freeAddr(t)
	alpha := helperStdioServer("alpha", markerA, "")
	beta := helperStdioServer("beta", markerB, "")

	h := startReloadGateway(t, reloadHTTPConfig(addr, alpha))
	waitUntil(t, "startup probe of alpha", func() bool { return spawnCount(t, markerA) == 1 })
	waitForState(t, h.gw.Manager(), "alpha", child.StateStopped, reloadWaitTimeout)
	if got := spawnCount(t, markerB); got != 0 {
		t.Fatalf("beta spawn count before reload = %d, want 0", got)
	}

	session := h.openSession(t)
	// A lone server needs no namespace; namespacing kicks in once beta is added.
	if got := session.listTools(t); !maps.Equal(got, map[string]bool{"echo": true}) {
		t.Fatalf("tools before reload = %v, want echo only", got)
	}

	h.writeConfig(t, h.configWith(alpha, beta))
	waitForStats(t, h.gw, "add reload", func(st observability.ReloadStats) bool {
		return st.Added == 1 && st.Failures == 0
	})
	session.waitForTools(t, map[string]bool{"alpha_echo": true, "beta_echo": true})
	session.assertAlive(t)

	if got := session.notificationsFor("notifications/tools/list_changed"); got < 1 {
		t.Fatalf("tools/list_changed notifications = %d, want >= 1", got)
	}
	betaSpawnsAfterProbe := spawnCount(t, markerB)
	if betaSpawnsAfterProbe != 1 {
		t.Fatalf("beta spawn count after probe = %d, want 1", betaSpawnsAfterProbe)
	}

	// Calling through the original session id lazily spawns beta once more.
	text := session.callTool(t, "beta_echo", `{"msg":"after-reload"}`)
	if !strings.HasPrefix(text, "beta:echo:") {
		t.Fatalf("beta tool result = %q, want prefix %q", text, "beta:echo:")
	}
	waitUntil(t, "beta lazy spawn", func() bool {
		return spawnCount(t, markerB) == betaSpawnsAfterProbe+1
	})
	if got := spawnCount(t, markerA); got != 1 {
		t.Fatalf("alpha spawn count changed unexpectedly: %d, want 1", got)
	}
	session.assertAlive(t)
}

// TestReloadInFlightCallDuringRemoval removes a server while a slow call to it
// is in flight. The call must complete and the session must remain usable.
func TestReloadInFlightCallDuringRemoval(t *testing.T) {
	slow := newSlowMCPChild(t, "slowalpha")
	addr := freeAddr(t)
	server := config.Server{Name: "slowalpha", Protocol: "http", URL: slow.server.URL}

	h := startReloadGateway(t, reloadHTTPConfig(addr, server))
	session := h.openSession(t)
	session.waitForTools(t, map[string]bool{"echo": true})

	type callResult struct {
		text string
		err  error
	}
	callDone := make(chan callResult, 1)
	go func() {
		text, err := func() (string, error) {
			resp, err := session.call(mcp.Request{
				JSONRPC: mcp.JSONRPCVersion,
				Method:  "tools/call",
				Params:  json.RawMessage(`{"name":"echo","arguments":{"msg":"slow"}}`),
			})
			if err != nil {
				return "", err
			}
			if resp.Error != nil {
				return "", resp.Error
			}
			var result mcp.CallToolResult
			if err := json.Unmarshal(resp.Result, &result); err != nil {
				return "", err
			}
			if len(result.Content) == 0 {
				return "", fmt.Errorf("empty call result: %+v", result)
			}
			return result.Content[0].Text, nil
		}()
		callDone <- callResult{text: text, err: err}
	}()

	select {
	case <-slow.started:
	case <-time.After(reloadWaitTimeout):
		t.Fatal("in-flight tools/call never reached the slow child")
	}

	// Removal reaches Retire while the call is active; Retire must drain it.
	h.writeConfig(t, h.configWith())
	waitForState(t, h.gw.Manager(), "slowalpha", child.StateDraining, reloadWaitTimeout)
	select {
	case got := <-callDone:
		t.Fatalf("in-flight call finished before release: text=%q err=%v", got.text, got.err)
	default:
	}

	slow.unblock()
	select {
	case got := <-callDone:
		if got.err != nil {
			t.Fatalf("in-flight call failed: %v", got.err)
		}
		if got.text != "slowalpha:echo:slow-done" {
			t.Fatalf("in-flight call result = %q, want slowalpha:echo:slow-done", got.text)
		}
	case <-time.After(reloadWaitTimeout):
		t.Fatal("in-flight call did not complete after release")
	}

	waitForStats(t, h.gw, "removal reload", func(st observability.ReloadStats) bool {
		return st.Removed == 1 && st.Failures == 0
	})
	session.waitForTools(t, map[string]bool{})
	session.assertAlive(t)
	if _, ok := h.gw.Manager().State("slowalpha"); ok {
		t.Fatal("removed server still managed after reload")
	}
	// The very same session still handles requests after the reload.
	if got := session.listTools(t); len(got) != 0 {
		t.Fatalf("tools/list after removal = %v, want empty", got)
	}
	session.assertAlive(t)
}

// TestReloadUpdateReprobesOnlyChangedServer changes one server's args and
// checks that only that server is retired and re-probed.
func TestReloadUpdateReprobesOnlyChangedServer(t *testing.T) {
	dir := t.TempDir()
	markerA := filepath.Join(dir, "alpha.spawns")
	markerB := filepath.Join(dir, "beta.spawns")
	addr := freeAddr(t)
	alpha := helperStdioServer("alpha", markerA, "")
	beta := helperStdioServer("beta", markerB, "")

	h := startReloadGateway(t, reloadHTTPConfig(addr, alpha, beta))
	waitUntil(t, "startup probes", func() bool {
		return spawnCount(t, markerA) == 1 && spawnCount(t, markerB) == 1
	})
	waitForState(t, h.gw.Manager(), "alpha", child.StateStopped, reloadWaitTimeout)
	waitForState(t, h.gw.Manager(), "beta", child.StateStopped, reloadWaitTimeout)

	session := h.openSession(t)
	session.waitForTools(t, map[string]bool{"alpha_echo": true, "beta_echo": true})

	updatedAlpha := alpha
	updatedAlpha.Args = append(append([]string(nil), alpha.Args...), "--reloaded")
	h.writeConfig(t, h.configWith(updatedAlpha, beta))

	waitForStats(t, h.gw, "update reload", func(st observability.ReloadStats) bool {
		return st.Updated == 1 && st.Failures == 0
	})
	waitUntil(t, "alpha re-probe", func() bool { return spawnCount(t, markerA) == 2 })
	waitForState(t, h.gw.Manager(), "alpha", child.StateStopped, reloadWaitTimeout)

	// Unchanged beta must never be touched by the reload: identical spawn
	// count and identical lifecycle state.
	if got := spawnCount(t, markerB); got != 1 {
		t.Fatalf("unchanged beta spawn count = %d, want 1", got)
	}
	if st, ok := h.gw.Manager().State("beta"); !ok || st != child.StateStopped {
		t.Fatalf("unchanged beta state = %q (present=%t), want stopped", st, ok)
	}

	session.waitForTools(t, map[string]bool{"alpha_echo": true, "beta_echo": true})
	if text := session.callTool(t, "alpha_echo", `{"msg":"updated"}`); !strings.HasPrefix(text, "alpha:echo:") {
		t.Fatalf("updated alpha tool result = %q, want prefix alpha:echo:", text)
	}
	if got := spawnCount(t, markerB); got != 1 {
		t.Fatalf("unchanged beta spawn count after call = %d, want 1", got)
	}
	session.assertAlive(t)
}

// TestReloadInvalidConfigKeepsLastGood covers both YAML parse failures and
// validation failures: last-good capabilities stay served until a valid file
// is written, at which point the reload applies on the live session.
func TestReloadInvalidConfigKeepsLastGood(t *testing.T) {
	tests := []struct {
		name    string
		invalid func(t *testing.T, h *reloadHarness, alpha config.Server)
	}{
		{
			name: "malformed yaml",
			invalid: func(t *testing.T, h *reloadHarness, _ config.Server) {
				h.writeRaw(t, "gateway: [unterminated\n  protocol: http\n")
			},
		},
		{
			name: "validation error",
			invalid: func(t *testing.T, h *reloadHarness, alpha config.Server) {
				bad := alpha
				bad.Command = "" // stdio servers require a command
				h.writeRaw(t, string(yamlBytes(t, h.configWith(bad))))
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			markerA := filepath.Join(dir, "alpha.spawns")
			markerB := filepath.Join(dir, "beta.spawns")
			alpha := helperStdioServer("alpha", markerA, "")
			beta := helperStdioServer("beta", markerB, "")

			h := startReloadGateway(t, reloadHTTPConfig(freeAddr(t), alpha))
			waitUntil(t, "startup probe of alpha", func() bool { return spawnCount(t, markerA) == 1 })
			session := h.openSession(t)
			session.waitForTools(t, map[string]bool{"echo": true})

			tc.invalid(t, h, alpha)
			waitForStats(t, h.gw, "rejected reload", func(st observability.ReloadStats) bool {
				return st.Failures == 1
			})
			// Bad configs never reach the registry or the child manager.
			if got := session.listTools(t); !maps.Equal(got, map[string]bool{"echo": true}) {
				t.Fatalf("tools after invalid config = %v, want last-good echo", got)
			}
			if got := spawnCount(t, markerA); got != 1 {
				t.Fatalf("alpha spawn count after invalid config = %d, want 1", got)
			}
			session.assertAlive(t)

			h.writeConfig(t, h.configWith(alpha, beta))
			waitForStats(t, h.gw, "valid reload after failure", func(st observability.ReloadStats) bool {
				return st.Added >= 1 && st.Failures == 1 && st.LastSuccessUnix > 0
			})
			session.waitForTools(t, map[string]bool{"alpha_echo": true, "beta_echo": true})
			if text := session.callTool(t, "beta_echo", `{"msg":"recovered"}`); !strings.HasPrefix(text, "beta:echo:") {
				t.Fatalf("beta tool result after recovery = %q, want prefix beta:echo:", text)
			}
			session.assertAlive(t)
		})
	}
}

// TestReloadRapidEditsObserveFinalConfig writes a burst of intermediate
// configs (directly and via atomic rename) and verifies only the final stable
// config is applied.
func TestReloadRapidEditsObserveFinalConfig(t *testing.T) {
	tests := []struct {
		name       string
		write      func(t *testing.T, h *reloadHarness, cfg *config.Config)
		checkStats bool
	}{
		{
			name: "rapid overwrites",
			write: func(t *testing.T, h *reloadHarness, cfg *config.Config) {
				h.writeConfig(t, cfg)
			},
		},
		{
			name: "atomic renames",
			write: func(t *testing.T, h *reloadHarness, cfg *config.Config) {
				h.writeAtomicConfig(t, cfg)
			},
			checkStats: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			markerA := filepath.Join(dir, "alpha.spawns")
			markerFinal := filepath.Join(dir, "final.spawns")
			alpha := helperStdioServer("alpha", markerA, "")
			final := helperStdioServer("final", markerFinal, "")

			h := startReloadGateway(t, reloadHTTPConfig(freeAddr(t), alpha))
			waitUntil(t, "startup probe of alpha", func() bool { return spawnCount(t, markerA) == 1 })
			session := h.openSession(t)
			session.waitForTools(t, map[string]bool{"echo": true})

			intermediates := make([]config.Server, 0, 3)
			for i := 0; i < 3; i++ {
				name := fmt.Sprintf("tmp%d", i)
				intermediates = append(intermediates,
					helperStdioServer(name, filepath.Join(dir, name+".spawns"), ""))
			}

			// All writes land well inside one poll interval plus the debounce
			// window, so no intermediate hash becomes stable long enough to emit.
			for _, srv := range intermediates {
				tc.write(t, h, h.configWith(alpha, srv))
			}
			tc.write(t, h, h.configWith(alpha, final))

			session.waitForTools(t, map[string]bool{"alpha_echo": true, "final_echo": true})
			if tc.checkStats {
				waitForStats(t, h.gw, "final config stats", func(st observability.ReloadStats) bool {
					return st.Added == 1 && st.Total == 1 && st.Failures == 0
				})
			}
			for _, srv := range intermediates {
				marker := filepath.Join(dir, srv.Name+".spawns")
				if got := spawnCount(t, marker); got != 0 {
					t.Fatalf("intermediate server %s was applied (spawn count %d)", srv.Name, got)
				}
				if _, ok := h.gw.Manager().State(srv.Name); ok {
					t.Fatalf("intermediate server %s is still managed", srv.Name)
				}
			}
			session.assertAlive(t)
		})
	}
}
