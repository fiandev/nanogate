package northbound

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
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

func TestHTTPServerAuthAndHealthz(t *testing.T) {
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
			name:       "healthz unauthenticated",
			method:     http.MethodGet,
			path:       "/healthz",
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
