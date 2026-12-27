package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeTempConfig(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "gateway-config.yaml")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatalf("write temp config: %v", err)
	}
	return p
}

func TestLoad_ValidAndDefaults(t *testing.T) {
	tests := []struct {
		name  string
		yaml  string
		env   map[string]string
		check func(t *testing.T, cfg *Config)
	}{
		{
			name: "stdio defaults",
			yaml: `
mcp_servers:
  - name: fs
    protocol: stdio
    command: npx
    args: ["-y", "server-fs"]
`,
			check: func(t *testing.T, cfg *Config) {
				if cfg.Gateway.Protocol != "stdio" {
					t.Fatalf("Protocol = %q, want stdio", cfg.Gateway.Protocol)
				}
				if cfg.Gateway.Listen != "" {
					t.Fatalf("Listen = %q, want empty for stdio", cfg.Gateway.Listen)
				}
				if cfg.Gateway.Optimization.IdleTimeoutSeconds != 300 {
					t.Fatalf("IdleTimeoutSeconds = %d, want 300", cfg.Gateway.Optimization.IdleTimeoutSeconds)
				}
				if len(cfg.MCPServers) != 1 {
					t.Fatalf("len(MCPServers) = %d, want 1", len(cfg.MCPServers))
				}
				srv := cfg.MCPServers[0]
				if srv.LazyLoad == nil || !*srv.LazyLoad {
					t.Fatalf("LazyLoad = %v, want true", srv.LazyLoad)
				}
				if !srv.IsLazyLoad() {
					t.Fatal("IsLazyLoad() = false, want true")
				}
			},
		},
		{
			name: "http defaults and env expansion",
			env: map[string]string{
				"NG_GW_TOKEN":  "gw-secret-123",
				"NG_DB_TOKEN":  "db-secret-456",
				"NG_DB_URL":    "https://db.internal/mcp",
				"NG_API_KEY":   "api-key-789",
				"NG_COOKIE_ID": "sess-xyz",
			},
			yaml: `
gateway:
  protocol: http
  auth_token: "${NG_GW_TOKEN}"
  optimization:
    idle_timeout_seconds: -5
mcp_servers:
  - name: remote_db
    protocol: http
    url: "${NG_DB_URL}"
    auth_token: "${NG_DB_TOKEN}"
    headers:
      X-API-Key: "${NG_API_KEY}"
    cookies:
      session: "${NG_COOKIE_ID}"
    namespace_prefix: "db_"
`,
			check: func(t *testing.T, cfg *Config) {
				if cfg.Gateway.Protocol != "http" {
					t.Fatalf("Protocol = %q, want http", cfg.Gateway.Protocol)
				}
				if cfg.Gateway.Listen != ":8080" {
					t.Fatalf("Listen = %q, want :8080", cfg.Gateway.Listen)
				}
				if cfg.Gateway.AuthToken != "gw-secret-123" {
					t.Fatalf("Gateway.AuthToken = %q, want gw-secret-123", cfg.Gateway.AuthToken)
				}
				if cfg.Gateway.Optimization.IdleTimeoutSeconds != 300 {
					t.Fatalf("IdleTimeoutSeconds = %d, want 300", cfg.Gateway.Optimization.IdleTimeoutSeconds)
				}
				srv := cfg.MCPServers[0]
				if srv.URL != "https://db.internal/mcp" {
					t.Fatalf("URL = %q, want https://db.internal/mcp", srv.URL)
				}
				if srv.AuthToken != "db-secret-456" {
					t.Fatalf("srv.AuthToken = %q, want db-secret-456", srv.AuthToken)
				}
				if srv.Headers["X-API-Key"] != "api-key-789" {
					t.Fatalf("srv.Headers[X-API-Key] = %q, want api-key-789", srv.Headers["X-API-Key"])
				}
				if srv.Cookies["session"] != "sess-xyz" {
					t.Fatalf("srv.Cookies[session] = %q, want sess-xyz", srv.Cookies["session"])
				}
				if !srv.IsLazyLoad() {
					t.Fatal("http server IsLazyLoad() = false, want true")
				}
			},
		},
		{
			name: "stdio env expansion",
			env: map[string]string{
				"NG_DISPLAY": ":1",
				"NG_XAUTH":   "/run/user/1000/Xauthority",
			},
			yaml: `
mcp_servers:
  - name: browser
    protocol: stdio
    command: bunx
    args: ["-y", "@playwright/mcp@latest"]
    env:
      DISPLAY: "${NG_DISPLAY}"
      XAUTHORITY: "${NG_XAUTH}"
      CUSTOM_LITERAL: "value-1"
      UNSET_VAR: "${NG_DEFINITELY_UNSET_VAR}"
`,
			check: func(t *testing.T, cfg *Config) {
				srv := cfg.MCPServers[0]
				if srv.Env["DISPLAY"] != ":1" {
					t.Fatalf("Env[DISPLAY] = %q, want :1", srv.Env["DISPLAY"])
				}
				if srv.Env["XAUTHORITY"] != "/run/user/1000/Xauthority" {
					t.Fatalf("Env[XAUTHORITY] = %q, want /run/user/1000/Xauthority", srv.Env["XAUTHORITY"])
				}
				if srv.Env["CUSTOM_LITERAL"] != "value-1" {
					t.Fatalf("Env[CUSTOM_LITERAL] = %q, want value-1", srv.Env["CUSTOM_LITERAL"])
				}
				if srv.Env["UNSET_VAR"] != "" {
					t.Fatalf("Env[UNSET_VAR] = %q, want empty", srv.Env["UNSET_VAR"])
				}
			},
		},
		{
			name: "explicit values preserved",
			yaml: `
gateway:
  protocol: http
  listen: "127.0.0.1:9090"
  optimization:
    idle_timeout_seconds: 60
mcp_servers:
  - name: eager_stdio
    protocol: stdio
    command: python3
    lazy_load: false
`,
			check: func(t *testing.T, cfg *Config) {
				if cfg.Gateway.Listen != "127.0.0.1:9090" {
					t.Fatalf("Listen = %q, want 127.0.0.1:9090", cfg.Gateway.Listen)
				}
				if cfg.Gateway.Optimization.IdleTimeoutSeconds != 60 {
					t.Fatalf("IdleTimeoutSeconds = %d, want 60", cfg.Gateway.Optimization.IdleTimeoutSeconds)
				}
				srv := cfg.MCPServers[0]
				if srv.LazyLoad == nil || *srv.LazyLoad {
					t.Fatalf("LazyLoad = %v, want false", srv.LazyLoad)
				}
				if srv.IsLazyLoad() {
					t.Fatal("IsLazyLoad() = true, want false")
				}
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			p := writeTempConfig(t, tc.yaml)
			cfg, err := Load(p)
			if err != nil {
				t.Fatalf("Load() unexpected error: %v", err)
			}
			tc.check(t, cfg)
		})
	}
}

func TestLoad_Errors(t *testing.T) {
	tests := []struct {
		name    string
		yaml    string
		wantErr string
	}{
		{
			name: "invalid gateway protocol",
			yaml: `
gateway:
  protocol: grpc
`,
			wantErr: "invalid protocol",
		},
		{
			name: "missing server name",
			yaml: `
mcp_servers:
  - protocol: stdio
    command: echo
`,
			wantErr: "server name missing or duplicated",
		},
		{
			name: "duplicate server name",
			yaml: `
mcp_servers:
  - name: dup
    protocol: stdio
    command: echo
  - name: dup
    protocol: http
    url: https://example.com/mcp
`,
			wantErr: "server name missing or duplicated",
		},
		{
			name: "invalid server protocol",
			yaml: `
mcp_servers:
  - name: bad
    protocol: ws
`,
			wantErr: "invalid protocol",
		},
		{
			name: "stdio missing command",
			yaml: `
mcp_servers:
  - name: no_cmd
    protocol: stdio
`,
			wantErr: "command required",
		},
		{
			name: "http missing url",
			yaml: `
mcp_servers:
  - name: no_url
    protocol: http
`,
			wantErr: "url required",
		},
		{
			name: "http empty header name",
			yaml: `
mcp_servers:
  - name: bad_hdr
    protocol: http
    url: https://example.com/mcp
    headers:
      "": val
`,
			wantErr: "header name must not be empty",
		},
		{
			name: "http empty cookie name",
			yaml: `
mcp_servers:
  - name: bad_cookie
    protocol: http
    url: https://example.com/mcp
    cookies:
      "": val
`,
			wantErr: "cookie name must not be empty",
		},
		{
			name: "stdio empty env name",
			yaml: `
mcp_servers:
  - name: bad_env
    protocol: stdio
    command: echo
    env:
      "": val
`,
			wantErr: "env name must not be empty",
		},
		{
			name:    "invalid yaml",
			yaml:    ":\n  - [unclosed",
			wantErr: "parse config",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := writeTempConfig(t, tc.yaml)
			_, err := Load(p)
			if err == nil {
				t.Fatalf("Load() succeeded, want error containing %q", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("Load() error = %q, want substring %q", err.Error(), tc.wantErr)
			}
		})
	}

	t.Run("missing file", func(t *testing.T) {
		_, err := Load(filepath.Join(t.TempDir(), "does-not-exist.yaml"))
		if err == nil {
			t.Fatal("Load() succeeded on missing file, want error")
		}
	})
}

func TestParse(t *testing.T) {
	tests := []struct {
		name    string
		yaml    string
		env     map[string]string
		wantErr string
		check   func(t *testing.T, cfg *Config)
	}{
		{
			name: "valid with env expansion and defaults",
			env: map[string]string{
				"NG_PARSE_TOKEN": "expanded-token",
			},
			yaml: `
gateway:
  protocol: http
  auth_token: "${NG_PARSE_TOKEN}"
mcp_servers:
  - name: svc
    protocol: stdio
    command: echo
    env:
      TOKEN: "${NG_PARSE_TOKEN}"
`,
			check: func(t *testing.T, cfg *Config) {
				if cfg.Gateway.Protocol != "http" || cfg.Gateway.Listen != ":8080" {
					t.Fatalf("gateway = %+v, want http defaults", cfg.Gateway)
				}
				if cfg.Gateway.AuthToken != "expanded-token" {
					t.Fatalf("Gateway.AuthToken = %q, want expanded-token", cfg.Gateway.AuthToken)
				}
				if cfg.Gateway.Optimization.IdleTimeoutSeconds != 300 {
					t.Fatalf("IdleTimeoutSeconds = %d, want 300", cfg.Gateway.Optimization.IdleTimeoutSeconds)
				}
				if len(cfg.MCPServers) != 1 || cfg.MCPServers[0].Env["TOKEN"] != "expanded-token" {
					t.Fatalf("MCPServers = %+v, want expanded token", cfg.MCPServers)
				}
				if cfg.MCPServers[0].LazyLoad == nil || !*cfg.MCPServers[0].LazyLoad {
					t.Fatal("LazyLoad = nil/false, want true default")
				}
			},
		},
		{
			name:    "invalid yaml",
			yaml:    ":\n  - [unclosed",
			wantErr: "parse config",
		},
		{
			name: "validation error",
			yaml: `
mcp_servers:
  - name: bad
    protocol: ws
`,
			wantErr: "invalid protocol",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			cfg, err := Parse([]byte(tc.yaml))
			if tc.wantErr != "" {
				if err == nil {
					t.Fatalf("Parse() succeeded, want error containing %q", tc.wantErr)
				}
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("Parse() error = %q, want substring %q", err.Error(), tc.wantErr)
				}
				if cfg != nil {
					t.Fatalf("Parse() config = %+v, want nil on error", cfg)
				}
				return
			}
			if err != nil {
				t.Fatalf("Parse() unexpected error: %v", err)
			}
			tc.check(t, cfg)

			// Load must produce the same result for the same bytes.
			p := writeTempConfig(t, tc.yaml)
			loaded, err := Load(p)
			if err != nil {
				t.Fatalf("Load() unexpected error: %v", err)
			}
			if !reflect.DeepEqual(cfg, loaded) {
				t.Fatalf("Parse() = %+v, Load() = %+v; want equal", cfg, loaded)
			}
		})
	}
}

func TestLoadParseErrorKeepsPath(t *testing.T) {
	p := writeTempConfig(t, ":\n  - [unclosed")
	_, err := Load(p)
	if err == nil {
		t.Fatal("Load() succeeded, want parse error")
	}
	if !strings.Contains(err.Error(), p) {
		t.Fatalf("Load() error = %q, want path %q", err.Error(), p)
	}
}

func TestPoolConfigParsingAndValidation(t *testing.T) {
	tests := []struct {
		name    string
		yaml    string
		wantErr string
		check   func(t *testing.T, cfg *Config)
	}{
		{
			name: "pooled mixed stdio and http with inheritance",
			yaml: `
mcp_servers:
  - name: math
    protocol: stdio
    command: /usr/bin/math-mcp
    namespace_prefix: "math_"
    strategy: least-latency
    health_check:
      failure_threshold: 2
      cooldown_seconds: 15
      interval_seconds: 5
    instances:
      - name: a
      - name: b
        args: ["--fast"]
      - name: c
        protocol: http
        url: https://math-c.internal/mcp
`,
			check: func(t *testing.T, cfg *Config) {
				srv := cfg.MCPServers[0]
				if !srv.IsPool() {
					t.Fatal("expected IsPool() = true")
				}
				if got := srv.EffectiveStrategy(); got != StrategyLeastLatency {
					t.Fatalf("EffectiveStrategy() = %q, want %q", got, StrategyLeastLatency)
				}
				hc := srv.EffectiveHealthCheck()
				if hc.FailureThreshold != 2 || hc.CooldownSeconds != 15 || hc.IntervalSeconds != 5 {
					t.Fatalf("EffectiveHealthCheck() = %+v, want {2 15 5}", hc)
				}
				insts := srv.ResolvedInstances()
				if len(insts) != 3 {
					t.Fatalf("len(ResolvedInstances) = %d, want 3", len(insts))
				}
				if insts[0].Name != "math/a" || insts[0].Command != "/usr/bin/math-mcp" || !insts[0].IsLazyLoad() {
					t.Fatalf("unexpected insts[0]: %+v", insts[0])
				}
				if insts[1].Name != "math/b" || len(insts[1].Args) != 1 || insts[1].Args[0] != "--fast" {
					t.Fatalf("unexpected insts[1]: %+v", insts[1])
				}
				if insts[2].Name != "math/c" || insts[2].Protocol != "http" || insts[2].URL != "https://math-c.internal/mcp" || !insts[2].IsLazyLoad() {
					t.Fatalf("unexpected insts[2]: %+v", insts[2])
				}
			},
		},
		{
			name: "invalid strategy rejected",
			yaml: `
mcp_servers:
  - name: math
    protocol: http
    url: https://math.internal/mcp
    strategy: random_walk
`,
			wantErr: "invalid strategy",
		},
		{
			name: "duplicate instance names rejected",
			yaml: `
mcp_servers:
  - name: math
    protocol: http
    instances:
      - name: dup
        url: https://a.internal/mcp
      - name: dup
        url: https://b.internal/mcp
`,
			wantErr: "duplicate instance name",
		},
		{
			name: "negative health check interval rejected",
			yaml: `
mcp_servers:
  - name: math
    protocol: http
    url: https://math.internal/mcp
    health_check:
      interval_seconds: -1
`,
			wantErr: "interval_seconds must be >= 0",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := Parse([]byte(tc.yaml))
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("Parse() err = %v, want substring %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Parse() unexpected error: %v", err)
			}
			tc.check(t, cfg)
		})
	}
}

func TestParseTokenSaver(t *testing.T) {
	tests := []struct {
		name    string
		yaml    string
		wantErr string
		check   func(t *testing.T, cfg *Config)
	}{
		{
			name: "defaults applied when enabled",
			yaml: `
gateway:
  optimization:
    token_saver:
      enabled: true
`,
			check: func(t *testing.T, cfg *Config) {
				ts := cfg.Gateway.Optimization.TokenSaver
				if !ts.Enabled {
					t.Fatal("expected enabled=true")
				}
				if ts.Provider != "rtk" {
					t.Fatalf("provider = %q, want rtk", ts.Provider)
				}
				if ts.Edition != "oss" {
					t.Fatalf("edition = %q, want oss", ts.Edition)
				}
				if ts.Version != "latest" {
					t.Fatalf("version = %q, want latest", ts.Version)
				}
				if !ts.IsAutoDownload() {
					t.Fatal("expected auto_download=true by default")
				}
				if ts.Telemetry {
					t.Fatal("expected telemetry=false")
				}
			},
		},
		{
			name: "telemetry true rejected",
			yaml: `
gateway:
  optimization:
    token_saver:
      enabled: true
      telemetry: true
`,
			wantErr: "token_saver.telemetry must be false",
		},
		{
			name: "invalid edition rejected",
			yaml: `
gateway:
  optimization:
    token_saver:
      enabled: true
      edition: enterprise
`,
			wantErr: "invalid token_saver.edition",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := Parse([]byte(tc.yaml))
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("Parse() err = %v, want substring %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Parse() unexpected error: %v", err)
			}
			tc.check(t, cfg)
		})
	}
}
