package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMiddleware(t *testing.T) {
	tests := []struct {
		name       string
		token      string
		headers    map[string]string
		wantStatus int
		wantCalled bool
	}{
		{
			name:       "valid bearer token",
			token:      "secret-token",
			headers:    map[string]string{"Authorization": "Bearer secret-token"},
			wantStatus: http.StatusOK,
			wantCalled: true,
		},
		{
			name:       "valid bearer token case-insensitive scheme",
			token:      "secret-token",
			headers:    map[string]string{"Authorization": "bearer secret-token"},
			wantStatus: http.StatusOK,
			wantCalled: true,
		},
		{
			name:       "valid x-api-key",
			token:      "secret-token",
			headers:    map[string]string{"X-API-Key": "secret-token"},
			wantStatus: http.StatusOK,
			wantCalled: true,
		},
		{
			name:       "missing credentials",
			token:      "secret-token",
			headers:    nil,
			wantStatus: http.StatusUnauthorized,
			wantCalled: false,
		},
		{
			name:       "invalid bearer token",
			token:      "secret-token",
			headers:    map[string]string{"Authorization": "Bearer wrong-token"},
			wantStatus: http.StatusUnauthorized,
			wantCalled: false,
		},
		{
			name:       "invalid bearer token different length",
			token:      "secret-token",
			headers:    map[string]string{"Authorization": "Bearer short"},
			wantStatus: http.StatusUnauthorized,
			wantCalled: false,
		},
		{
			name:       "invalid x-api-key",
			token:      "secret-token",
			headers:    map[string]string{"X-API-Key": "wrong"},
			wantStatus: http.StatusUnauthorized,
			wantCalled: false,
		},
		{
			name:       "unsupported auth scheme",
			token:      "secret-token",
			headers:    map[string]string{"Authorization": "Basic c2VjcmV0"},
			wantStatus: http.StatusUnauthorized,
			wantCalled: false,
		},
		{
			name:       "empty configured token fails closed with bearer",
			token:      "",
			headers:    map[string]string{"Authorization": "Bearer "},
			wantStatus: http.StatusUnauthorized,
			wantCalled: false,
		},
		{
			name:       "empty configured token fails closed without headers",
			token:      "",
			headers:    nil,
			wantStatus: http.StatusUnauthorized,
			wantCalled: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				called = true
				w.WriteHeader(http.StatusOK)
			})

			req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()

			Middleware(tc.token, next).ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tc.wantStatus)
			}
			if called != tc.wantCalled {
				t.Fatalf("next called = %v, want %v", called, tc.wantCalled)
			}
			if tc.wantStatus == http.StatusUnauthorized {
				if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
					t.Fatalf("Content-Type = %q, want application/json", ct)
				}
				var body map[string]string
				if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
					t.Fatalf("invalid JSON body: %v", err)
				}
				if body["error"] != "unauthorized" {
					t.Fatalf("body error = %q, want unauthorized", body["error"])
				}
			}
		})
	}
}
