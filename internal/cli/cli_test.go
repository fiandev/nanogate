package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fiandev/nanogate/internal/config"
)

func TestRenderStartup_HTTP(t *testing.T) {
	tests := []struct {
		name         string
		listen       string
		authToken    string
		wantURL      string
		wantAuthText string
	}{
		{
			name:         "bearer required on :8080",
			listen:       ":8080",
			authToken:    "secret-token",
			wantURL:      "http://localhost:8080",
			wantAuthText: "Bearer required",
		},
		{
			name:         "open on 127.0.0.1:9090",
			listen:       "127.0.0.1:9090",
			authToken:    "",
			wantURL:      "http://127.0.0.1:9090",
			wantAuthText: "open (no auth_token)",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			cfg := &config.Config{
				Gateway: config.Gateway{
					Protocol:     "http",
					Listen:       tc.listen,
					AuthToken:    tc.authToken,
					Optimization: config.Optimization{IdleTimeoutSeconds: 120},
				},
			}
			RenderStartup(&buf, StartupInfo{
				ConfigPath: "gateway-config.yaml",
				Config:     cfg,
				Statuses: []ServerStatus{
					{Name: "fs", Protocol: "stdio", Ready: true, Tools: 5, Resources: 2, Prompts: 1},
				},
			})

			out := buf.String()
			for _, want := range []string{
				"gateway-config.yaml",
				"http",
				"120s",
				"fs",
				"ready",
				tc.wantURL,
				tc.wantURL + "/mcp",
				tc.wantURL + "/sse",
				tc.wantURL + "/message",
				tc.wantURL + "/health",
				tc.wantAuthText,
			} {
				if !strings.Contains(out, want) {
					t.Errorf("output missing %q\ngot:\n%s", want, out)
				}
			}
		})
	}
}

func TestRenderStartup_Stdio(t *testing.T) {
	var buf bytes.Buffer
	cfg := &config.Config{
		Gateway: config.Gateway{
			Protocol:     "stdio",
			Optimization: config.Optimization{IdleTimeoutSeconds: 0},
		},
	}

	relCfg := filepath.Join("configs", "gateway-config.yaml")
	wantAbsCfg, err := filepath.Abs(relCfg)
	if err != nil {
		t.Fatalf("filepath.Abs: %v", err)
	}

	RenderStartup(&buf, StartupInfo{
		ConfigPath: relCfg,
		Config:     cfg,
		Executable: "/usr/local/bin/nanogate",
		Statuses: []ServerStatus{
			{Name: "github", Protocol: "http", Ready: true, Tools: 12, Resources: 0, Prompts: 3},
		},
	})

	out := buf.String()
	if !strings.Contains(out, "disabled") {
		t.Errorf("expected idle timeout disabled, got:\n%s", out)
	}

	idx := strings.Index(out, "{")
	if idx == -1 {
		t.Fatalf("expected JSON snippet in output:\n%s", out)
	}
	var parsed struct {
		MCPServers map[string]struct {
			Command string   `json:"command"`
			Args    []string `json:"args"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(out[idx:]), &parsed); err != nil {
		t.Fatalf("invalid JSON snippet: %v\nraw:\n%s", err, out[idx:])
	}
	entry, ok := parsed.MCPServers["nanogate"]
	if !ok {
		t.Fatalf("missing mcpServers.nanogate in %+v", parsed)
	}
	if entry.Command != "/usr/local/bin/nanogate" {
		t.Errorf("command = %q, want /usr/local/bin/nanogate", entry.Command)
	}
	if len(entry.Args) != 2 || entry.Args[0] != "-config" || entry.Args[1] != wantAbsCfg {
		t.Errorf("args = %v, want [-config %s]", entry.Args, wantAbsCfg)
	}
}

func TestRenderStartup_FailedServers(t *testing.T) {
	var buf bytes.Buffer
	cfg := &config.Config{
		Gateway: config.Gateway{Protocol: "stdio"},
	}

	RenderStartup(&buf, StartupInfo{
		ConfigPath: "gateway-config.yaml",
		Config:     cfg,
		Executable: "nanogate",
		Statuses: []ServerStatus{
			{Name: "ok-srv", Protocol: "stdio", Ready: true, Tools: 3},
			{Name: "cached-srv", Protocol: "stdio", Ready: true, Cached: true, Tools: 4},
			{Name: "err-srv", Protocol: "stdio", Ready: false, Err: errors.New("spawn failed")},
			{Name: "fail-srv", Protocol: "http", Ready: false},
		},
	})

	out := buf.String()
	for _, want := range []string{
		"ok-srv", "ready",
		"cached-srv", "ready (cached)",
		"err-srv", "error: spawn failed",
		"fail-srv", "failed",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q\ngot:\n%s", want, out)
		}
	}
}
