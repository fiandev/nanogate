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
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fiandev/nanogate/internal/mcp"
)

type handlerFunc func(ctx context.Context, req mcp.Request, emit func(json.RawMessage) error) (mcp.Response, error)

func (f handlerFunc) Handle(ctx context.Context, req mcp.Request, emit func(json.RawMessage) error) (mcp.Response, error) {
	return f(ctx, req, emit)
}

func testLogger() *slog.Logger {
	return slog.New(slog.NewJSONHandler(io.Discard, nil))
}

func TestStdioServer(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		inputs     []string
		handler    handlerFunc
		wantCount  int
		checkResps func(t *testing.T, resps []mcp.Response)
	}{
		{
			name:   "single request",
			inputs: []string{`{"jsonrpc":"2.0","id":1,"method":"ping"}`},
			handler: func(_ context.Context, req mcp.Request, _ func(json.RawMessage) error) (mcp.Response, error) {
				resp, _ := mcp.NewResponse(req.ID, map[string]string{"pong": "ok"})
				return *resp, nil
			},
			wantCount: 1,
			checkResps: func(t *testing.T, resps []mcp.Response) {
				t.Helper()
				if string(resps[0].ID) != "1" || resps[0].Error != nil {
					t.Fatalf("unexpected response: %+v", resps[0])
				}
			},
		},
		{
			name:   "notification produces no response",
			inputs: []string{`{"jsonrpc":"2.0","method":"notifications/initialized"}`, `{"jsonrpc":"2.0","id":2,"method":"ping"}`},
			handler: func(_ context.Context, req mcp.Request, _ func(json.RawMessage) error) (mcp.Response, error) {
				if mcp.IsNotification(&req) {
					return mcp.Response{}, nil
				}
				resp, _ := mcp.NewResponse(req.ID, "ok")
				return *resp, nil
			},
			wantCount: 1,
			checkResps: func(t *testing.T, resps []mcp.Response) {
				t.Helper()
				if string(resps[0].ID) != "2" {
					t.Fatalf("expected id 2, got %s", resps[0].ID)
				}
			},
		},
		{
			name:   "stdio passes nil emit and returns full response",
			inputs: []string{`{"jsonrpc":"2.0","id":3,"method":"tools/call"}`},
			handler: func(_ context.Context, req mcp.Request, emit func(json.RawMessage) error) (mcp.Response, error) {
				if emit != nil {
					return mcp.Response{}, errors.New("expected nil emit over stdio")
				}
				resp, _ := mcp.NewResponse(req.ID, "done")
				return *resp, nil
			},
			wantCount: 1,
			checkResps: func(t *testing.T, resps []mcp.Response) {
				t.Helper()
				if string(resps[0].ID) != "3" || resps[0].Error != nil {
					t.Fatalf("expected final response id 3 without error, got %+v", resps[0])
				}
			},
		},
		{
			name:   "invalid json returns parse error",
			inputs: []string{`{bad json`},
			handler: func(_ context.Context, _ mcp.Request, _ func(json.RawMessage) error) (mcp.Response, error) {
				t.Fatal("handler should not be called on parse error")
				return mcp.Response{}, nil
			},
			wantCount: 1,
			checkResps: func(t *testing.T, resps []mcp.Response) {
				t.Helper()
				if resps[0].Error == nil || resps[0].Error.Code != mcp.ParseError {
					t.Fatalf("expected parse error, got %+v", resps[0].Error)
				}
			},
		},
		{
			name:   "handler error maps to rpc error",
			inputs: []string{`{"jsonrpc":"2.0","id":4,"method":"fail"}`},
			handler: func(_ context.Context, _ mcp.Request, _ func(json.RawMessage) error) (mcp.Response, error) {
				return mcp.Response{}, errors.New("boom")
			},
			wantCount: 1,
			checkResps: func(t *testing.T, resps []mcp.Response) {
				t.Helper()
				if resps[0].Error == nil || resps[0].Error.Code != mcp.InternalError {
					t.Fatalf("expected internal error, got %+v", resps[0].Error)
				}
			},
		},
		{
			name: "concurrent requests",
			inputs: []string{
				`{"jsonrpc":"2.0","id":10,"method":"slow"}`,
				`{"jsonrpc":"2.0","id":11,"method":"fast"}`,
				`{"jsonrpc":"2.0","id":12,"method":"fast"}`,
			},
			handler: func(_ context.Context, req mcp.Request, _ func(json.RawMessage) error) (mcp.Response, error) {
				if req.Method == "slow" {
					time.Sleep(20 * time.Millisecond)
				}
				resp, _ := mcp.NewResponse(req.ID, req.Method)
				return *resp, nil
			},
			wantCount: 3,
			checkResps: func(t *testing.T, resps []mcp.Response) {
				t.Helper()
				seen := map[string]bool{}
				for _, r := range resps {
					seen[string(r.ID)] = true
				}
				for _, id := range []string{"10", "11", "12"} {
					if !seen[id] {
						t.Fatalf("missing response id %s", id)
					}
				}
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			inR, inW := io.Pipe()
			outR, outW := io.Pipe()

			srv := NewStdioServer(inR, outW, tc.handler, testLogger())

			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()

			errCh := make(chan error, 1)
			go func() {
				err := srv.Run(ctx)
				_ = outW.Close()
				errCh <- err
			}()

			go func() {
				for _, line := range tc.inputs {
					_, _ = io.WriteString(inW, line+"\n")
				}
				_ = inW.Close()
			}()

			var resps []mcp.Response
			scanner := bufio.NewScanner(outR)
			for scanner.Scan() {
				var r mcp.Response
				if err := json.Unmarshal(scanner.Bytes(), &r); err != nil {
					t.Fatalf("invalid json output %q: %v", scanner.Text(), err)
				}
				resps = append(resps, r)
			}
			if err := scanner.Err(); err != nil {
				t.Fatalf("scanner error: %v", err)
			}

			if err := <-errCh; err != nil {
				t.Fatalf("Run error: %v", err)
			}
			if len(resps) != tc.wantCount {
				t.Fatalf("got %d responses, want %d", len(resps), tc.wantCount)
			}
			if tc.checkResps != nil {
				tc.checkResps(t, resps)
			}
		})
	}
}

func TestStdioServerCtxCancel(t *testing.T) {
	t.Parallel()

	inR, inW := io.Pipe()
	defer inW.Close()
	outR, outW := io.Pipe()
	defer outR.Close()
	defer outW.Close()

	srv := NewStdioServer(inR, outW, handlerFunc(func(_ context.Context, _ mcp.Request, _ func(json.RawMessage) error) (mcp.Response, error) {
		return mcp.Response{}, nil
	}), testLogger())

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- srv.Run(ctx)
	}()

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("expected nil on ctx cancel, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("StdioServer.Run did not exit on ctx cancel")
	}
}

func TestHTTPServerAuthAndhealth(t *testing.T) {
	t.Parallel()

	srv := NewHTTPServer(":0", "secret-token", handlerFunc(func(_ context.Context, req mcp.Request, _ func(json.RawMessage) error) (mcp.Response, error) {
		resp, _ := mcp.NewResponse(req.ID, "ok")
		return *resp, nil
	}), testLogger())

	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	tests := []struct {
		name       string
		method     string
		path       string
		headers    map[string]string
		body       string
		wantStatus int
	}{
		{
			name:       "health unauthenticated",
			method:     http.MethodGet,
			path:       "/health",
			wantStatus: http.StatusOK,
		},
		{
			name:       "mcp missing auth",
			method:     http.MethodPost,
			path:       "/mcp",
			body:       `{"jsonrpc":"2.0","id":1,"method":"ping"}`,
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "mcp wrong bearer",
			method:     http.MethodPost,
			path:       "/mcp",
			headers:    map[string]string{"Authorization": "Bearer wrong"},
			body:       `{"jsonrpc":"2.0","id":1,"method":"ping"}`,
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "mcp valid bearer",
			method:     http.MethodPost,
			path:       "/mcp",
			headers:    map[string]string{"Authorization": "Bearer secret-token"},
			body:       `{"jsonrpc":"2.0","id":1,"method":"ping"}`,
			wantStatus: http.StatusOK,
		},
		{
			name:       "mcp valid api key",
			method:     http.MethodPost,
			path:       "/mcp",
			headers:    map[string]string{"X-API-Key": "secret-token"},
			body:       `{"jsonrpc":"2.0","id":1,"method":"ping"}`,
			wantStatus: http.StatusOK,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			req, err := http.NewRequest(tc.method, ts.URL+tc.path, strings.NewReader(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}

			res, err := ts.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()

			if res.StatusCode != tc.wantStatus {
				t.Fatalf("got status %d, want %d", res.StatusCode, tc.wantStatus)
			}
		})
	}
}

func TestHTTPServerMCP(t *testing.T) {
	t.Parallel()

	const token = "tok"

	tests := []struct {
		name            string
		accept          string
		body            string
		handler         handlerFunc
		wantStatus      int
		wantContentType string
		checkBody       func(t *testing.T, body []byte)
	}{
		{
			name:   "json response",
			accept: "application/json",
			body:   `{"jsonrpc":"2.0","id":1,"method":"ping"}`,
			handler: func(_ context.Context, req mcp.Request, _ func(json.RawMessage) error) (mcp.Response, error) {
				resp, _ := mcp.NewResponse(req.ID, map[string]string{"ok": "yes"})
				return *resp, nil
			},
			wantStatus:      http.StatusOK,
			wantContentType: "application/json",
			checkBody: func(t *testing.T, body []byte) {
				t.Helper()
				var resp mcp.Response
				if err := json.Unmarshal(body, &resp); err != nil {
					t.Fatalf("invalid json: %v", err)
				}
				if string(resp.ID) != "1" || resp.Error != nil {
					t.Fatalf("unexpected response: %+v", resp)
				}
			},
		},
		{
			name:   "accept sse but no emit falls back to json",
			accept: "application/json, text/event-stream",
			body:   `{"jsonrpc":"2.0","id":2,"method":"ping"}`,
			handler: func(_ context.Context, req mcp.Request, _ func(json.RawMessage) error) (mcp.Response, error) {
				resp, _ := mcp.NewResponse(req.ID, "pong")
				return *resp, nil
			},
			wantStatus:      http.StatusOK,
			wantContentType: "application/json",
		},
		{
			name:   "accept sse with emit streams sse",
			accept: "text/event-stream",
			body:   `{"jsonrpc":"2.0","id":3,"method":"tools/call"}`,
			handler: func(_ context.Context, req mcp.Request, emit func(json.RawMessage) error) (mcp.Response, error) {
				if err := emit(json.RawMessage(`{"jsonrpc":"2.0","method":"notifications/progress","params":{"p":1}}`)); err != nil {
					return mcp.Response{}, err
				}
				resp, _ := mcp.NewResponse(req.ID, "finished")
				return *resp, nil
			},
			wantStatus:      http.StatusOK,
			wantContentType: "text/event-stream",
			checkBody: func(t *testing.T, body []byte) {
				t.Helper()
				s := string(body)
				if !strings.Contains(s, "data: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\"") {
					t.Fatalf("missing emitted sse event in %q", s)
				}
				if !strings.Contains(s, "data: {\"jsonrpc\":\"2.0\",\"id\":3,\"result\":\"finished\"}\n\n") {
					t.Fatalf("missing final sse response in %q", s)
				}
			},
		},
		{
			name:   "invalid json returns 400",
			accept: "application/json",
			body:   `{bad`,
			handler: func(_ context.Context, _ mcp.Request, _ func(json.RawMessage) error) (mcp.Response, error) {
				return mcp.Response{}, nil
			},
			wantStatus:      http.StatusBadRequest,
			wantContentType: "application/json",
		},
		{
			name:   "notification returns 202",
			accept: "application/json",
			body:   `{"jsonrpc":"2.0","method":"notifications/initialized"}`,
			handler: func(_ context.Context, _ mcp.Request, _ func(json.RawMessage) error) (mcp.Response, error) {
				return mcp.Response{}, nil
			},
			wantStatus: http.StatusAccepted,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			srv := NewHTTPServer(":0", token, tc.handler, testLogger())
			ts := httptest.NewServer(srv.Handler())
			defer ts.Close()

			req, err := http.NewRequest(http.MethodPost, ts.URL+"/mcp", strings.NewReader(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+token)
			if tc.accept != "" {
				req.Header.Set("Accept", tc.accept)
			}

			res, err := ts.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()

			if res.StatusCode != tc.wantStatus {
				t.Fatalf("got status %d, want %d", res.StatusCode, tc.wantStatus)
			}
			if tc.wantContentType != "" && !strings.HasPrefix(res.Header.Get("Content-Type"), tc.wantContentType) {
				t.Fatalf("got content-type %q, want %q", res.Header.Get("Content-Type"), tc.wantContentType)
			}
			body, err := io.ReadAll(res.Body)
			if err != nil {
				t.Fatal(err)
			}
			if tc.checkBody != nil {
				tc.checkBody(t, body)
			}
		})
	}
}

func TestHTTPServerMCPSSEFlushesWithoutBuffering(t *testing.T) {
	t.Parallel()

	const token = "tok"
	unblock := make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(unblock) })

	srv := NewHTTPServer(":0", token, handlerFunc(func(ctx context.Context, req mcp.Request, emit func(json.RawMessage) error) (mcp.Response, error) {
		if err := emit(json.RawMessage(`{"jsonrpc":"2.0","method":"chunk","params":1}`)); err != nil {
			return mcp.Response{}, err
		}
		select {
		case <-unblock:
		case <-ctx.Done():
			return mcp.Response{}, ctx.Err()
		}
		resp, _ := mcp.NewResponse(req.ID, "done")
		return *resp, nil
	}), testLogger())

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	req, err := http.NewRequest(http.MethodPost, ts.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":9,"method":"stream"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "text/event-stream")

	res, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()

	br := bufio.NewReader(res.Body)
	lineCh := make(chan string, 1)
	go func() {
		line, _ := br.ReadString('\n')
		lineCh <- line
	}()

	select {
	case line := <-lineCh:
		if !strings.Contains(line, `"method":"chunk"`) {
			t.Fatalf("unexpected first flushed line: %q", line)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for unbuffered SSE flush")
	}

	once.Do(func() { close(unblock) })
	rest, err := io.ReadAll(br)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(rest, []byte(`"result":"done"`)) {
		t.Fatalf("missing final response in %q", string(rest))
	}
}

func TestHTTPServerLegacySSE(t *testing.T) {
	t.Parallel()

	const token = "tok"
	srv := NewHTTPServer(":0", token, handlerFunc(func(_ context.Context, req mcp.Request, emit func(json.RawMessage) error) (mcp.Response, error) {
		if err := emit(json.RawMessage(`{"jsonrpc":"2.0","method":"progress"}`)); err != nil {
			return mcp.Response{}, err
		}
		resp, _ := mcp.NewResponse(req.ID, "sse-ok")
		return *resp, nil
	}), testLogger())

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	sseReq, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/sse", nil)
	if err != nil {
		t.Fatal(err)
	}
	sseReq.Header.Set("Authorization", "Bearer "+token)

	sseRes, err := ts.Client().Do(sseReq)
	if err != nil {
		t.Fatal(err)
	}
	defer sseRes.Body.Close()

	if sseRes.StatusCode != http.StatusOK {
		t.Fatalf("GET /sse status = %d, want 200", sseRes.StatusCode)
	}

	scanner := bufio.NewScanner(sseRes.Body)
	var endpoint string
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "data: /message?sessionId=") {
			endpoint = strings.TrimPrefix(line, "data: ")
			break
		}
	}
	if endpoint == "" {
		t.Fatalf("did not receive endpoint event, err=%v", scanner.Err())
	}

	// Unknown sessionId returns 404.
	badReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/message?sessionId=nope", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	badReq.Header.Set("Authorization", "Bearer "+token)
	badRes, err := ts.Client().Do(badReq)
	if err != nil {
		t.Fatal(err)
	}
	badRes.Body.Close()
	if badRes.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown sessionId status = %d, want 404", badRes.StatusCode)
	}

	// Valid POST /message pushes emitted event + final response onto SSE stream.
	msgReq, err := http.NewRequest(http.MethodPost, ts.URL+endpoint, strings.NewReader(`{"jsonrpc":"2.0","id":7,"method":"ping"}`))
	if err != nil {
		t.Fatal(err)
	}
	msgReq.Header.Set("Authorization", "Bearer "+token)
	msgRes, err := ts.Client().Do(msgReq)
	if err != nil {
		t.Fatal(err)
	}
	msgRes.Body.Close()
	if msgRes.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /message status = %d, want 202", msgRes.StatusCode)
	}

	var dataLines []string
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "data: ") {
			dataLines = append(dataLines, strings.TrimPrefix(line, "data: "))
			if len(dataLines) == 2 {
				break
			}
		}
	}
	if len(dataLines) != 2 {
		t.Fatalf("expected 2 SSE data lines, got %v (err=%v)", dataLines, scanner.Err())
	}
	if !strings.Contains(dataLines[0], `"method":"progress"`) {
		t.Fatalf("unexpected first SSE event: %s", dataLines[0])
	}
	if !strings.Contains(dataLines[1], `"result":"sse-ok"`) {
		t.Fatalf("unexpected second SSE event: %s", dataLines[1])
	}
}

// testSession is a configurable Session for hub tests.
type testSession struct {
	id     string
	notify func(mcp.Notification) error
}

func (s *testSession) ID() string                      { return s.id }
func (s *testSession) Notify(n mcp.Notification) error { return s.notify(n) }

func waitHubSessions(t *testing.T, hub *Hub, want int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		hub.mu.RLock()
		got := len(hub.sessions)
		hub.mu.RUnlock()
		if got == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("hub sessions = %d, want %d", got, want)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func TestHubBroadcast(t *testing.T) {
	t.Parallel()

	block := make(chan struct{})
	defer close(block)

	tests := []struct {
		name          string
		behaviors     map[string]string // id -> "record" | "closed" | "slow"
		unregister    []string
		wantErr       bool
		wantDelivered []string
		wantFast      bool
	}{
		{
			name:          "two sessions both receive broadcast",
			behaviors:     map[string]string{"a": "record", "b": "record"},
			wantDelivered: []string{"a", "b"},
		},
		{
			name:          "unregistered session receives nothing",
			behaviors:     map[string]string{"a": "record", "b": "record"},
			unregister:    []string{"a"},
			wantDelivered: []string{"b"},
		},
		{
			name:          "closed session does not block healthy session",
			behaviors:     map[string]string{"closed": "closed", "ok": "record"},
			wantErr:       true,
			wantDelivered: []string{"ok"},
			wantFast:      true,
		},
		{
			name:          "slow session does not block healthy session",
			behaviors:     map[string]string{"slow": "slow", "ok": "record"},
			wantErr:       true,
			wantDelivered: []string{"ok"},
			wantFast:      true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			hub := NewHub(testLogger())

			var mu sync.Mutex
			delivered := map[string]mcp.Notification{}
			unregister := map[string]func(){}
			for id, behavior := range tc.behaviors {
				notify := func(mcp.Notification) error { return nil }
				switch behavior {
				case "record":
					notify = func(n mcp.Notification) error {
						mu.Lock()
						delivered[id] = n
						mu.Unlock()
						return nil
					}
				case "closed":
					notify = func(mcp.Notification) error { return errSessionClosed }
				case "slow":
					notify = func(mcp.Notification) error {
						<-block
						return nil
					}
				}
				unregister[id] = hub.Register(&testSession{id: id, notify: notify})
			}
			for _, id := range tc.unregister {
				unregister[id]()
				unregister[id]() // idempotent
			}

			// Empty JSONRPC must be filled in for every recipient.
			n := mcp.Notification{Method: "notifications/tools/list_changed"}
			start := time.Now()
			err := hub.Broadcast(n)
			elapsed := time.Since(start)

			if tc.wantErr && err == nil {
				t.Fatal("Broadcast error = nil, want non-nil")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("Broadcast error = %v, want nil", err)
			}
			if tc.wantFast && elapsed > 150*time.Millisecond {
				t.Fatalf("Broadcast took %s, want < 150ms", elapsed)
			}

			mu.Lock()
			got := make(map[string]mcp.Notification, len(delivered))
			for id, n := range delivered {
				got[id] = n
			}
			mu.Unlock()
			if len(got) != len(tc.wantDelivered) {
				t.Fatalf("delivered to %d sessions, want %d", len(got), len(tc.wantDelivered))
			}
			for _, id := range tc.wantDelivered {
				n, ok := got[id]
				if !ok {
					t.Fatalf("session %s did not receive notification", id)
				}
				if n.JSONRPC != mcp.JSONRPCVersion || n.Method != "notifications/tools/list_changed" {
					t.Fatalf("session %s got %+v", id, n)
				}
			}
		})
	}
}

func TestHubConcurrentRegisterBroadcast(t *testing.T) {
	t.Parallel()

	hub := NewHub(testLogger())
	n := mcp.Notification{JSONRPC: mcp.JSONRPCVersion, Method: "notifications/prompts/list_changed"}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			id := fmt.Sprintf("session-%d", i)
			unregister := hub.Register(&testSession{id: id, notify: func(mcp.Notification) error { return nil }})
			time.Sleep(time.Millisecond)
			unregister()
		}(i)
		go func() {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				_ = hub.Broadcast(n)
			}
		}()
	}
	wg.Wait()
	waitHubSessions(t, hub, 0)
}

// gatedWriter blocks its first Write so a response holds the stdio output
// lock while a broadcast is attempted.
type gatedWriter struct {
	w       io.Writer
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (gw *gatedWriter) Write(p []byte) (int, error) {
	gw.once.Do(func() {
		close(gw.started)
		<-gw.release
	})
	return gw.w.Write(p)
}

func readOutputLine(t *testing.T, lines <-chan string) string {
	t.Helper()
	select {
	case line, ok := <-lines:
		if !ok {
			t.Fatal("output stream closed")
		}
		return line
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for stdio output line")
		return ""
	}
}

func TestStdioNotificationOrdering(t *testing.T) {
	t.Parallel()

	inR, inW := io.Pipe()
	defer inW.Close()
	pr, pw := io.Pipe()
	defer pw.Close()

	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()

	gw := &gatedWriter{w: pw, started: started, release: release}
	hub := NewHub(testLogger())
	srv := NewStdioServer(inR, gw, handlerFunc(func(_ context.Context, req mcp.Request, _ func(json.RawMessage) error) (mcp.Response, error) {
		resp, _ := mcp.NewResponse(req.ID, "ok")
		return *resp, nil
	}), testLogger(), WithHub(hub))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()
	waitHubSessions(t, hub, 1)

	go func() { _, _ = io.WriteString(inW, `{"jsonrpc":"2.0","id":1,"method":"ping"}`+"\n") }()

	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("response write did not start")
	}

	lines := make(chan string, 4)
	go func() {
		scanner := bufio.NewScanner(pr)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
		close(lines)
	}()

	n := mcp.Notification{JSONRPC: mcp.JSONRPCVersion, Method: "notifications/tools/list_changed"}
	if err := hub.Broadcast(n); err == nil {
		t.Fatal("Broadcast error = nil, want drop while response holds write lock")
	}

	unblock()
	// The in-flight response completes first and remains a single NDJSON line.
	var resp mcp.Response
	if err := json.Unmarshal([]byte(readOutputLine(t, lines)), &resp); err != nil {
		t.Fatalf("first line is not a response: %v", err)
	}
	if string(resp.ID) != "1" || resp.Error != nil {
		t.Fatalf("unexpected response: %+v", resp)
	}

	// Once the writer is free, the notification is delivered after the response.
	if err := hub.Broadcast(n); err != nil {
		t.Fatalf("second Broadcast error = %v", err)
	}
	var got mcp.Notification
	if err := json.Unmarshal([]byte(readOutputLine(t, lines)), &got); err != nil {
		t.Fatalf("second line is not a notification: %v", err)
	}
	if got.JSONRPC != n.JSONRPC || got.Method != n.Method {
		t.Fatalf("unexpected notification: %+v", got)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("StdioServer.Run did not exit")
	}
	waitHubSessions(t, hub, 0)
}

// TestStdioNotifyBoundedOnSlowWriter verifies that a writer wedged behind a
// long-running response cannot hold Broadcast (and therefore a config reload)
// indefinitely. The notification is dropped with an error within a bounded
// time instead of blocking on the output lock forever.
func TestStdioNotifyBoundedOnSlowWriter(t *testing.T) {
	t.Parallel()

	inR, inW := io.Pipe()
	defer inW.Close()

	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()

	// io.Discard lets the gated write finish as soon as it is released, so the
	// test need not drain an output pipe.
	gw := &gatedWriter{w: io.Discard, started: started, release: release}
	hub := NewHub(testLogger())
	srv := NewStdioServer(inR, gw, handlerFunc(func(_ context.Context, req mcp.Request, _ func(json.RawMessage) error) (mcp.Response, error) {
		resp, _ := mcp.NewResponse(req.ID, "ok")
		return *resp, nil
	}), testLogger(), WithHub(hub))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Run(ctx) }()
	waitHubSessions(t, hub, 1)

	// Hold writeMu with a response whose Write blocks until we release it.
	go func() { _, _ = io.WriteString(inW, `{"jsonrpc":"2.0","id":1,"method":"ping"}`+"\n") }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("response write did not start")
	}

	n := mcp.Notification{JSONRPC: mcp.JSONRPCVersion, Method: "notifications/tools/list_changed"}
	start := time.Now()
	err := hub.Broadcast(n)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("Broadcast error = nil, want drop while response holds write lock")
	}
	if elapsed > 250*time.Millisecond {
		t.Fatalf("Broadcast took %s with a wedged writer, want < 250ms", elapsed)
	}
}

func TestSSESessionNotify(t *testing.T) {
	t.Parallel()

	n := mcp.Notification{JSONRPC: mcp.JSONRPCVersion, Method: "notifications/resources/list_changed"}
	tests := []struct {
		name      string
		prefill   int
		closeDone bool
		wantErr   error
	}{
		{name: "queues notification", wantErr: nil},
		{name: "full queue drops", prefill: 1, wantErr: errNotifyFull},
		{name: "closed session drops", closeDone: true, wantErr: errSessionClosed},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sess := &sseSession{id: "s", ch: make(chan []byte, 1), done: make(chan struct{})}
			for i := 0; i < tc.prefill; i++ {
				sess.ch <- []byte("existing")
			}
			if tc.closeDone {
				close(sess.done)
			}

			start := time.Now()
			err := sess.Notify(n)
			if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
				t.Fatalf("Notify blocked for %s", elapsed)
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("Notify error = %v, want %v", err, tc.wantErr)
			}
			if tc.wantErr == nil {
				var got mcp.Notification
				if err := json.Unmarshal(<-sess.ch, &got); err != nil {
					t.Fatalf("invalid queued notification: %v", err)
				}
				if got.Method != n.Method {
					t.Fatalf("got method %q, want %q", got.Method, n.Method)
				}
			}
		})
	}
}

type sseStream struct {
	res *http.Response
	br  *bufio.Reader
}

func waitListener(t *testing.T, addr string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("listener %s did not start", addr)
}

func readSSEData(t *testing.T, br *bufio.Reader) string {
	t.Helper()
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("read sse data: %v", err)
		}
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "data: ") {
			return strings.TrimPrefix(line, "data: ")
		}
	}
}

func openSSE(t *testing.T, baseURL, token string, ctx context.Context) *sseStream {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/sse", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = res.Body.Close() })
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET /sse status = %d, want 200", res.StatusCode)
	}
	br := bufio.NewReader(res.Body)
	readSSEData(t, br) // endpoint event
	return &sseStream{res: res, br: br}
}

func TestHubSSESessionLifecycle(t *testing.T) {
	t.Parallel()

	const token = "tok"
	n := mcp.Notification{JSONRPC: mcp.JSONRPCVersion, Method: "notifications/tools/list_changed"}
	tests := []struct {
		name           string
		shutdownServer bool
	}{
		{name: "unregisters on client disconnect"},
		{name: "unregisters on server shutdown", shutdownServer: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			hub := NewHub(testLogger())
			handler := handlerFunc(func(_ context.Context, req mcp.Request, _ func(json.RawMessage) error) (mcp.Response, error) {
				resp, _ := mcp.NewResponse(req.ID, "ok")
				return *resp, nil
			})

			baseURL := ""
			var srv *HTTPServer
			runErr := make(chan error, 1)
			var cancelRun context.CancelFunc
			if tc.shutdownServer {
				ln, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				addr := ln.Addr().String()
				_ = ln.Close()
				srv = NewHTTPServer(addr, token, handler, testLogger(), WithHub(hub))
				runCtx, cancel := context.WithCancel(context.Background())
				cancelRun = cancel
				defer cancel()
				go func() { runErr <- srv.Run(runCtx) }()
				baseURL = "http://" + addr
				waitListener(t, addr)
			} else {
				srv = NewHTTPServer(":0", token, handler, testLogger(), WithHub(hub))
				ts := httptest.NewServer(srv.Handler())
				defer ts.Close()
				baseURL = ts.URL
			}

			clientCtx, cancelClient := context.WithCancel(context.Background())
			defer cancelClient()
			stream := openSSE(t, baseURL, token, clientCtx)
			waitHubSessions(t, hub, 1)

			if err := hub.Broadcast(n); err != nil {
				t.Fatalf("Broadcast error = %v", err)
			}
			var got mcp.Notification
			if err := json.Unmarshal([]byte(readSSEData(t, stream.br)), &got); err != nil {
				t.Fatalf("invalid broadcast notification: %v", err)
			}
			if got.Method != n.Method {
				t.Fatalf("got method %q, want %q", got.Method, n.Method)
			}

			if tc.shutdownServer {
				cancelRun()
				select {
				case err := <-runErr:
					if err != nil {
						t.Fatalf("Run error: %v", err)
					}
				case <-time.After(3 * time.Second):
					t.Fatal("HTTPServer.Run did not shut down")
				}
			} else {
				cancelClient()
				_ = stream.res.Body.Close()
			}
			waitHubSessions(t, hub, 0)
		})
	}
}

func TestHTTPServerGracefulShutdown(t *testing.T) {
	t.Parallel()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	srv := NewHTTPServer(addr, "tok", handlerFunc(func(_ context.Context, req mcp.Request, _ func(json.RawMessage) error) (mcp.Response, error) {
		resp, _ := mcp.NewResponse(req.ID, "ok")
		return *resp, nil
	}), testLogger())

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.Run(ctx)
	}()

	// Wait briefly for listener, then cancel.
	time.Sleep(30 * time.Millisecond)
	cancel()

	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("Run shutdown error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("HTTPServer.Run did not shut down in time")
	}
}
