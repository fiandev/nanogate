package southbound

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fiandev/nanogate/internal/config"
	"github.com/fiandev/nanogate/internal/mcp"
)

func TestNewClient(t *testing.T) {
	tests := []struct {
		name    string
		cfg     config.Server
		wantErr bool
	}{
		{
			name: "stdio valid",
			cfg: config.Server{
				Name:     "local",
				Protocol: "stdio",
				Command:  "echo",
			},
		},
		{
			name: "stdio missing command",
			cfg: config.Server{
				Name:     "local-bad",
				Protocol: "stdio",
			},
			wantErr: true,
		},
		{
			name: "http valid",
			cfg: config.Server{
				Name:     "remote",
				Protocol: "http",
				URL:      "http://127.0.0.1:9999/mcp",
			},
		},
		{
			name: "http missing url",
			cfg: config.Server{
				Name:     "remote-bad",
				Protocol: "http",
			},
			wantErr: true,
		},
		{
			name: "unsupported protocol",
			cfg: config.Server{
				Name:     "grpc",
				Protocol: "grpc",
			},
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			client, err := NewClient(tc.cfg, nil)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if client == nil {
				t.Fatalf("expected non-nil client")
			}
			_ = client.Close()
		})
	}
}

// TestHelperProcess acts as a fake stdio MCP server when GO_WANT_HELPER_PROCESS=1.
func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") != "1" {
		return
	}

	fmt.Fprintln(os.Stderr, "helper-started")

	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	var writeMu sync.Mutex

	send := func(resp *mcp.Response) {
		b, _ := json.Marshal(resp)
		writeMu.Lock()
		_, _ = os.Stdout.Write(append(b, '\n'))
		writeMu.Unlock()
	}

	var wg sync.WaitGroup
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var req mcp.Request
		if err := json.Unmarshal(line, &req); err != nil {
			continue
		}
		if mcp.IsNotification(&req) {
			fmt.Fprintf(os.Stderr, "notif:%s\n", req.Method)
			continue
		}

		wg.Add(1)
		go func(r mcp.Request) {
			defer wg.Done()
			switch r.Method {
			case "initialize":
				res := mcp.InitializeResult{
					ProtocolVersion: mcpProtocolVersion,
					ServerInfo:      mcp.Implementation{Name: "helper", Version: "1.0"},
				}
				resp, _ := mcp.NewResponse(r.ID, res)
				send(resp)
			case "echo":
				var p struct {
					Msg     string `json:"msg"`
					DelayMS int    `json:"delay_ms"`
					RPCFail bool   `json:"rpc_fail"`
					Crash   bool   `json:"crash"`
					EnvKey  string `json:"env_key"`
				}
				_ = json.Unmarshal(r.Params, &p)
				if p.Crash {
					os.Exit(2)
				}
				if p.DelayMS > 0 {
					time.Sleep(time.Duration(p.DelayMS) * time.Millisecond)
				}
				if p.RPCFail {
					send(mcp.NewErrorResponse(r.ID, mcp.NewInvalidParams("bad param")))
					return
				}
				out := map[string]string{
					"msg": p.Msg,
					"env": os.Getenv(p.EnvKey),
				}
				resp, _ := mcp.NewResponse(r.ID, out)
				send(resp)
			default:
				send(mcp.NewErrorResponse(r.ID, mcp.NewMethodNotFound(r.Method)))
			}
		}(req)
	}
	wg.Wait()
	os.Exit(0)
}

func newHelperStdioClient(t *testing.T, logBuf *bytes.Buffer, extraEnv ...string) *StdioClient {
	t.Helper()
	var muBuf sync.Mutex
	logger := slog.New(slog.NewJSONHandler(&syncWriter{mu: &muBuf, buf: logBuf}, &slog.HandlerOptions{Level: slog.LevelDebug}))
	cfg := config.Server{
		Name:     "helper-stdio",
		Protocol: "stdio",
		Command:  os.Args[0],
		Args:     []string{"-test.run=TestHelperProcess", "--"},
	}
	env := append([]string{"GO_WANT_HELPER_PROCESS=1"}, extraEnv...)
	return NewStdioClient(cfg, logger, env...)
}

type syncWriter struct {
	mu  *sync.Mutex
	buf *bytes.Buffer
}

func (w *syncWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}

func TestStdioClient(t *testing.T) {
	t.Run("concurrent calls, out-of-order responses, notify, stream, env, stderr", func(t *testing.T) {
		var logBuf bytes.Buffer
		client := newHelperStdioClient(t, &logBuf, "NANOGATE_TEST_ENV=hello-env")
		defer func() { _ = client.Close() }()

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		if err := client.Start(ctx); err != nil {
			t.Fatalf("Start failed: %v", err)
		}

		type callSpec struct {
			id      string
			msg     string
			delayMS int
			rpcFail bool
		}
		specs := []callSpec{
			{id: `"slow"`, msg: "first", delayMS: 80},
			{id: `"fast"`, msg: "second", delayMS: 5},
			{id: `"err"`, rpcFail: true},
		}

		var wg sync.WaitGroup
		errs := make(chan error, len(specs))
		for _, sp := range specs {
			wg.Add(1)
			go func(s callSpec) {
				defer wg.Done()
				params, _ := json.Marshal(map[string]any{
					"msg":      s.msg,
					"delay_ms": s.delayMS,
					"rpc_fail": s.rpcFail,
					"env_key":  "NANOGATE_TEST_ENV",
				})
				resp, err := client.Call(ctx, mcp.Request{
					ID:     json.RawMessage(s.id),
					Method: "echo",
					Params: params,
				})
				if err != nil {
					errs <- fmt.Errorf("%s: call error: %w", s.id, err)
					return
				}
				if s.rpcFail {
					if resp.Error == nil || resp.Error.Code != mcp.InvalidParams {
						errs <- fmt.Errorf("%s: expected InvalidParams, got %+v", s.id, resp.Error)
					}
					return
				}
				if resp.Error != nil {
					errs <- fmt.Errorf("%s: unexpected rpc error: %v", s.id, resp.Error)
					return
				}
				var got map[string]string
				if err := json.Unmarshal(resp.Result, &got); err != nil {
					errs <- err
					return
				}
				if got["msg"] != s.msg || got["env"] != "hello-env" {
					errs <- fmt.Errorf("%s: got %+v", s.id, got)
				}
			}(sp)
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatal(err)
		}

		var streamed []json.RawMessage
		params, _ := json.Marshal(map[string]any{"msg": "streamed"})
		if err := client.CallStream(ctx, mcp.Request{Method: "echo", Params: params}, func(raw json.RawMessage) error {
			streamed = append(streamed, raw)
			return nil
		}); err != nil {
			t.Fatalf("CallStream failed: %v", err)
		}
		if len(streamed) != 1 || !strings.Contains(string(streamed[0]), "streamed") {
			t.Fatalf("unexpected CallStream output: %s", streamed)
		}

		if err := client.Notify(ctx, mcp.Notification{Method: "custom/ping"}); err != nil {
			t.Fatalf("Notify failed: %v", err)
		}

		if err := client.Close(); err != nil {
			t.Fatalf("Close failed: %v", err)
		}
		// Idempotent close
		if err := client.Close(); err != nil {
			t.Fatalf("second Close failed: %v", err)
		}

		logs := logBuf.String()
		if !strings.Contains(logs, "helper-started") || !strings.Contains(logs, "notif:notifications/initialized") {
			t.Fatalf("expected stderr lines in slog output, got: %s", logs)
		}
	})

	t.Run("context cancellation", func(t *testing.T) {
		var logBuf bytes.Buffer
		client := newHelperStdioClient(t, &logBuf)
		defer func() { _ = client.Close() }()

		startCtx, startCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer startCancel()
		if err := client.Start(startCtx); err != nil {
			t.Fatalf("Start failed: %v", err)
		}

		callCtx, callCancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		defer callCancel()
		params, _ := json.Marshal(map[string]any{"delay_ms": 500})
		_, err := client.Call(callCtx, mcp.Request{Method: "echo", Params: params})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected DeadlineExceeded, got %v", err)
		}
	})

	t.Run("child crash fails pending call", func(t *testing.T) {
		var logBuf bytes.Buffer
		client := newHelperStdioClient(t, &logBuf)
		defer func() { _ = client.Close() }()

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := client.Start(ctx); err != nil {
			t.Fatalf("Start failed: %v", err)
		}

		params, _ := json.Marshal(map[string]any{"crash": true})
		_, err := client.Call(ctx, mcp.Request{Method: "echo", Params: params})
		if err == nil {
			t.Fatalf("expected error on child crash, got nil")
		}
		if !strings.Contains(err.Error(), "helper-started") {
			t.Fatalf("expected stderr context in crash error, got: %v", err)
		}
	})

	t.Run("forwards XAUTHORITY and Server.Env non-empty values", func(t *testing.T) {
		t.Setenv("XAUTHORITY", "/tmp/test-xauth")
		t.Setenv("DISPLAY", ":99")

		var logBuf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
		cfg := config.Server{
			Name:     "helper-env",
			Protocol: "stdio",
			Command:  os.Args[0],
			Args:     []string{"-test.run=TestHelperProcess", "--"},
			Env: map[string]string{
				"DISPLAY":         "", // empty expanded value must not clobber baseEnv DISPLAY
				"WAYLAND_DISPLAY": "wayland-0",
				"CUSTOM_VAR":      "custom-val",
			},
		}
		client := NewStdioClient(cfg, logger, "GO_WANT_HELPER_PROCESS=1")
		defer func() { _ = client.Close() }()

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := client.Start(ctx); err != nil {
			t.Fatalf("Start failed: %v", err)
		}

		checkEnv := func(key, want string) {
			t.Helper()
			params, _ := json.Marshal(map[string]any{"env_key": key})
			resp, err := client.Call(ctx, mcp.Request{Method: "echo", Params: params})
			if err != nil {
				t.Fatalf("Call(%s) failed: %v", key, err)
			}
			var got map[string]string
			if err := json.Unmarshal(resp.Result, &got); err != nil {
				t.Fatalf("Unmarshal(%s) failed: %v", key, err)
			}
			if got["env"] != want {
				t.Fatalf("child env %s = %q, want %q", key, got["env"], want)
			}
		}

		checkEnv("XAUTHORITY", "/tmp/test-xauth")
		checkEnv("DISPLAY", ":99")
		checkEnv("WAYLAND_DISPLAY", "wayland-0")
		checkEnv("CUSTOM_VAR", "custom-val")
	})
}

func TestHTTPClient(t *testing.T) {
	const validToken = "secret-token-123"
	const sessionID = "sess-abc"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+validToken {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var req mcp.Request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if mcp.IsNotification(&req) {
			w.WriteHeader(http.StatusAccepted)
			return
		}

		w.Header().Set("Mcp-Session-Id", sessionID)

		switch req.Method {
		case "initialize":
			resp, _ := mcp.NewResponse(req.ID, mcp.InitializeResult{
				ProtocolVersion: mcpProtocolVersion,
				ServerInfo:      mcp.Implementation{Name: "http-helper", Version: "1.0"},
			})
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(resp)

		case "json/echo":
			if r.Header.Get("Mcp-Session-Id") != sessionID {
				http.Error(w, "missing session id", http.StatusBadRequest)
				return
			}
			resp, _ := mcp.NewResponse(req.ID, map[string]string{"mode": "json"})
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(resp)

		case "sse/single":
			w.Header().Set("Content-Type", "text/event-stream")
			flusher, _ := w.(http.Flusher)
			resp, _ := mcp.NewResponse(req.ID, map[string]string{"mode": "sse"})
			b, _ := json.Marshal(resp)
			fmt.Fprintf(w, "data: %s\n\n", b)
			if flusher != nil {
				flusher.Flush()
			}

		case "sse/stream":
			w.Header().Set("Content-Type", "text/event-stream")
			flusher, _ := w.(http.Flusher)
			for i := 1; i <= 3; i++ {
				resp, _ := mcp.NewResponse(req.ID, map[string]int{"chunk": i})
				b, _ := json.Marshal(resp)
				fmt.Fprintf(w, "data: %s\n\n", b)
				if flusher != nil {
					flusher.Flush()
				}
			}

		case "slow":
			select {
			case <-time.After(500 * time.Millisecond):
				resp, _ := mcp.NewResponse(req.ID, map[string]bool{"ok": true})
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(resp)
			case <-r.Context().Done():
				return
			}

		default:
			resp := mcp.NewErrorResponse(req.ID, mcp.NewMethodNotFound(req.Method))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(resp)
		}
	}))
	defer srv.Close()

	tests := []struct {
		name      string
		token     string
		start     bool
		run       func(t *testing.T, c *HTTPClient)
		wantStart bool
	}{
		{
			name:  "handshake + json + sse + stream + notify",
			token: validToken,
			start: true,
			run: func(t *testing.T, c *HTTPClient) {
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()

				resp, err := c.Call(ctx, mcp.Request{Method: "json/echo"})
				if err != nil {
					t.Fatalf("json/echo failed: %v", err)
				}
				if !strings.Contains(string(resp.Result), `"json"`) {
					t.Fatalf("unexpected json result: %s", resp.Result)
				}

				resp, err = c.Call(ctx, mcp.Request{Method: "sse/single"})
				if err != nil {
					t.Fatalf("sse/single failed: %v", err)
				}
				if !strings.Contains(string(resp.Result), `"sse"`) {
					t.Fatalf("unexpected sse result: %s", resp.Result)
				}

				var chunks []string
				err = c.CallStream(ctx, mcp.Request{Method: "sse/stream"}, func(raw json.RawMessage) error {
					chunks = append(chunks, string(raw))
					return nil
				})
				if err != nil {
					t.Fatalf("sse/stream failed: %v", err)
				}
				if len(chunks) != 3 {
					t.Fatalf("expected 3 streamed chunks, got %d: %v", len(chunks), chunks)
				}

				if err := c.Notify(ctx, mcp.Notification{Method: "ping"}); err != nil {
					t.Fatalf("Notify failed: %v", err)
				}
			},
		},
		{
			name:      "unauthorized token",
			token:     "wrong-token",
			start:     true,
			wantStart: true,
		},
		{
			name:  "context timeout",
			token: validToken,
			start: false,
			run: func(t *testing.T, c *HTTPClient) {
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
				defer cancel()
				_, err := c.Call(ctx, mcp.Request{Method: "slow"})
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("expected DeadlineExceeded, got %v", err)
				}
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			client := NewHTTPClient(config.Server{
				Name:      "test-http",
				Protocol:  "http",
				URL:       srv.URL,
				AuthToken: tc.token,
			}, nil)
			defer func() { _ = client.Close() }()

			if tc.start {
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				err := client.Start(ctx)
				cancel()
				if tc.wantStart {
					if err == nil {
						t.Fatalf("expected Start error, got nil")
					}
					return
				}
				if err != nil {
					t.Fatalf("Start failed: %v", err)
				}
			}

			if tc.run != nil {
				tc.run(t, client)
			}
		})
	}
	t.Run("custom headers and cookies", func(t *testing.T) {
		var gotAPIKey, gotCustom string
		var gotCookies []*http.Cookie

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAPIKey = r.Header.Get("X-API-Key")
			gotCustom = r.Header.Get("X-Custom")
			gotCookies = r.Cookies()

			var req mcp.Request
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			resp, _ := mcp.NewResponse(req.ID, map[string]bool{"ok": true})
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(resp)
		}))
		defer srv.Close()

		client := NewHTTPClient(config.Server{
			Name:     "hdr-http",
			Protocol: "http",
			URL:      srv.URL,
			Headers: map[string]string{
				"X-API-Key": "key-123",
				"X-Custom":  "val-456",
			},
			Cookies: map[string]string{
				"session": "sess-789",
				"pref":    "dark",
			},
		}, nil)
		defer func() { _ = client.Close() }()

		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if _, err := client.Call(ctx, mcp.Request{Method: "ping"}); err != nil {
			t.Fatalf("Call failed: %v", err)
		}

		if gotAPIKey != "key-123" || gotCustom != "val-456" {
			t.Fatalf("headers = (%q, %q), want (key-123, val-456)", gotAPIKey, gotCustom)
		}
		cookieMap := make(map[string]string, len(gotCookies))
		for _, ck := range gotCookies {
			cookieMap[ck.Name] = ck.Value
		}
		if cookieMap["session"] != "sess-789" || cookieMap["pref"] != "dark" {
			t.Fatalf("cookies = %v, want session=sess-789, pref=dark", cookieMap)
		}
	})

	t.Run("empty authorization header rejected", func(t *testing.T) {
		client := NewHTTPClient(config.Server{
			Name:     "empty-auth",
			Protocol: "http",
			URL:      "http://127.0.0.1:1/mcp",
			Headers: map[string]string{
				"Authorization": "Bearer ",
			},
		}, nil)
		defer func() { _ = client.Close() }()

		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_, err := client.Call(ctx, mcp.Request{Method: "ping"})
		if err == nil || !strings.Contains(err.Error(), "empty Authorization header") {
			t.Fatalf("expected empty Authorization header error, got: %v", err)
		}
	})

	t.Run("authorization header whitespace normalized", func(t *testing.T) {
		var gotAuth string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAuth = r.Header.Get("Authorization")
			var req mcp.Request
			_ = json.NewDecoder(r.Body).Decode(&req)
			resp, _ := mcp.NewResponse(req.ID, map[string]bool{"ok": true})
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(resp)
		}))
		defer srv.Close()

		client := NewHTTPClient(config.Server{
			Name:     "norm-auth",
			Protocol: "http",
			URL:      srv.URL,
			Headers: map[string]string{
				"Authorization": "Bearer   tok-123  ",
			},
		}, nil)
		defer func() { _ = client.Close() }()

		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if _, err := client.Call(ctx, mcp.Request{Method: "ping"}); err != nil {
			t.Fatalf("Call failed: %v", err)
		}
		if gotAuth != "Bearer tok-123" {
			t.Fatalf("Authorization = %q, want %q", gotAuth, "Bearer tok-123")
		}
	})
}

func TestDefaultInitializeParams(t *testing.T) {
	raw, err := defaultInitializeParams()
	if err != nil {
		t.Fatalf("defaultInitializeParams: %v", err)
	}

	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatalf("unmarshal params: %v", err)
	}
	caps, ok := obj["capabilities"]
	if !ok {
		t.Fatalf("params.capabilities missing in %s", raw)
	}
	if string(caps) != "{}" {
		t.Fatalf("params.capabilities = %s, want {}", caps)
	}
}
