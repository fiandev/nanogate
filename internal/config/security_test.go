package config

import (
	"strings"
	"testing"
)

func TestParseSecurityConfig(t *testing.T) {
	yamlCfg := `
gateway:
  protocol: stdio
  security:
    enabled: true
    default_permit: ASK
    ask_timeout_seconds: 30
    rules:
      - path: /etc/**
        permit: deny
      - path: ~/.ssh/**
        permit: Always-Ask
        tools: ["read_file", "fs_*"]
mcp_servers:
  - name: fs
    protocol: stdio
    command: echo
    security:
      default_permit: allow
      rules:
        - path: /tmp/**
          permit: allow
`
	cfg, err := Parse([]byte(yamlCfg))
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if !cfg.Gateway.Security.IsEnabled() {
		t.Fatal("expected gateway security to be enabled")
	}
	if cfg.Gateway.Security.DefaultPermit != PermitAsk {
		t.Fatalf("got default_permit %q, want %q", cfg.Gateway.Security.DefaultPermit, PermitAsk)
	}
	if cfg.Gateway.Security.AskTimeoutSeconds != 30 {
		t.Fatalf("got ask_timeout_seconds %d, want 30", cfg.Gateway.Security.AskTimeoutSeconds)
	}
	if len(cfg.Gateway.Security.Rules) != 2 {
		t.Fatalf("got %d global rules, want 2", len(cfg.Gateway.Security.Rules))
	}
	if cfg.Gateway.Security.Rules[1].Permit != PermitAlwaysAsk {
		t.Fatalf("got rule[1].permit %q, want %q", cfg.Gateway.Security.Rules[1].Permit, PermitAlwaysAsk)
	}
	if cfg.MCPServers[0].Security.DefaultPermit != PermitAllow {
		t.Fatalf("got server default_permit %q, want %q", cfg.MCPServers[0].Security.DefaultPermit, PermitAllow)
	}
}

func TestValidateSecurityErrors(t *testing.T) {
	cases := []struct {
		name string
		yaml string
		want string
	}{
		{
			name: "invalid default_permit",
			yaml: `
gateway:
  security:
    default_permit: block
`,
			want: "invalid default_permit",
		},
		{
			name: "invalid rule permit",
			yaml: `
gateway:
  security:
    rules:
      - path: /etc/**
        permit: forbid
`,
			want: "is invalid",
		},
		{
			name: "empty rule path",
			yaml: `
gateway:
  security:
    rules:
      - path: ""
        permit: deny
`,
			want: "must not be empty",
		},
		{
			name: "negative ask_timeout_seconds",
			yaml: `
gateway:
  security:
    ask_timeout_seconds: -5
`,
			want: "ask_timeout_seconds must be >= 0",
		},
		{
			name: "invalid server rule permit",
			yaml: `
mcp_servers:
  - name: fs
    protocol: stdio
    command: echo
    security:
      rules:
        - path: /etc
          permit: nope
`,
			want: "server fs.security",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.yaml))
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not contain %q", err.Error(), tc.want)
			}
		})
	}
}
