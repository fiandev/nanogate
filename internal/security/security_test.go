package security

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/fiandev/nanogate/internal/config"
)

type mockAsker struct {
	approve bool
	err     error
	calls   atomic.Int32
	lastReq AskRequest
}

func (m *mockAsker) Ask(_ context.Context, req AskRequest) (bool, error) {
	m.calls.Add(1)
	m.lastReq = req
	return m.approve, m.err
}

func boolPtr(b bool) *bool { return &b }

func TestEngineFourPermits(t *testing.T) {
	cfg := &config.Config{
		Gateway: config.Gateway{
			Security: config.Security{
				Enabled:       boolPtr(true),
				DefaultPermit: config.PermitAllow,
				Rules: []config.SecurityRule{
					{Path: "/etc/**", Permit: config.PermitDeny},
					{Path: "/var/log/**", Permit: config.PermitAsk},
					{Path: "/root/**", Permit: config.PermitAlwaysAsk},
					{Path: "/tmp/**", Permit: config.PermitAllow},
				},
			},
		},
	}
	eng := NewEngine(cfg)
	ctx := context.Background()

	// 1. allow
	if err := eng.Check(ctx, "s1", "fs", "read_file", json.RawMessage(`{"arguments":{"path":"/tmp/test.txt"}}`), nil); err != nil {
		t.Fatalf("expected allow for /tmp/test.txt, got %v", err)
	}

	// 2. deny
	err := eng.Check(ctx, "s1", "fs", "read_file", json.RawMessage(`{"arguments":{"path":"/etc/passwd"}}`), &mockAsker{approve: true})
	if !errors.Is(err, ErrDenied) {
		t.Fatalf("expected ErrDenied for /etc/passwd, got %v", err)
	}

	// 3. ask -> asks once, caches per session
	asker := &mockAsker{approve: true}
	if err := eng.Check(ctx, "s1", "fs", "read_file", json.RawMessage(`{"arguments":{"path":"/var/log/syslog"}}`), asker); err != nil {
		t.Fatalf("expected ask approval, got %v", err)
	}
	if got := asker.calls.Load(); got != 1 {
		t.Fatalf("expected 1 ask call, got %d", got)
	}
	// Second call in same session should NOT ask again
	if err := eng.Check(ctx, "s1", "fs", "read_file", json.RawMessage(`{"arguments":{"path":"/var/log/syslog"}}`), asker); err != nil {
		t.Fatalf("expected cached session approval, got %v", err)
	}
	if got := asker.calls.Load(); got != 1 {
		t.Fatalf("expected still 1 ask call after session cache hit, got %d", got)
	}
	// Different session MUST ask again
	if err := eng.Check(ctx, "s2", "fs", "read_file", json.RawMessage(`{"arguments":{"path":"/var/log/syslog"}}`), asker); err != nil {
		t.Fatalf("expected ask approval in s2, got %v", err)
	}
	if got := asker.calls.Load(); got != 2 {
		t.Fatalf("expected 2 ask calls across sessions, got %d", got)
	}

	// 4. always-ask -> asks EVERY time even in same session
	alwaysAsker := &mockAsker{approve: true}
	for i := 1; i <= 3; i++ {
		if err := eng.Check(ctx, "s1", "fs", "read_file", json.RawMessage(`{"arguments":{"path":"/root/.bashrc"}}`), alwaysAsker); err != nil {
			t.Fatalf("call %d expected approval, got %v", i, err)
		}
		if got := int(alwaysAsker.calls.Load()); got != i {
			t.Fatalf("call %d: expected %d ask calls, got %d", i, i, got)
		}
	}

	// 5. Fallback to deny when asker is nil (client doesn't support elicitation)
	if err := eng.Check(ctx, "s3", "fs", "read_file", json.RawMessage(`{"arguments":{"path":"/var/log/syslog"}}`), nil); !errors.Is(err, ErrDenied) {
		t.Fatalf("expected ErrDenied when asker is nil for ask, got %v", err)
	}
	if err := eng.Check(ctx, "s3", "fs", "read_file", json.RawMessage(`{"arguments":{"path":"/root/.bashrc"}}`), nil); !errors.Is(err, ErrDenied) {
		t.Fatalf("expected ErrDenied when asker is nil for always-ask, got %v", err)
	}

	// 6. Declined ask -> denied and NOT cached
	declineAsker := &mockAsker{approve: false}
	if err := eng.Check(ctx, "s4", "fs", "read_file", json.RawMessage(`{"arguments":{"path":"/var/log/syslog"}}`), declineAsker); !errors.Is(err, ErrDenied) {
		t.Fatalf("expected ErrDenied on decline, got %v", err)
	}
	if eng.isSessionApproved("s4", "fs", []string{"/var/log/syslog"}) {
		t.Fatal("declined request must not be cached as approved")
	}
}

func TestPathExtractionAndMatching(t *testing.T) {
	home, _ := os.UserHomeDir()
	cfg := &config.Config{
		Gateway: config.Gateway{
			Security: config.Security{
				Enabled:       boolPtr(true),
				DefaultPermit: config.PermitAllow,
				Rules: []config.SecurityRule{
					{Path: "/etc", Permit: config.PermitDeny},
					{Path: "~/.ssh/**", Permit: config.PermitDeny},
					{Path: "**/.env*", Permit: config.PermitAsk},
					{Path: "/workspace/**", Permit: config.PermitDeny, Tools: []string{"write_*"}},
				},
			},
		},
	}
	eng := NewEngine(cfg)
	ctx := context.Background()

	cases := []struct {
		name    string
		tool    string
		params  string
		wantErr bool
	}{
		{
			name:    "folder prefix exact",
			tool:    "list_dir",
			params:  `{"arguments":{"path":"/etc"}}`,
			wantErr: true,
		},
		{
			name:    "folder prefix child",
			tool:    "read_file",
			params:  `{"arguments":{"path":"/etc/hosts"}}`,
			wantErr: true,
		},
		{
			name:    "folder prefix boundary does not match /etc2",
			tool:    "read_file",
			params:  `{"arguments":{"path":"/etc2/hosts"}}`,
			wantErr: false,
		},
		{
			name:    "home tilde expansion",
			tool:    "read_file",
			params:  `{"arguments":{"file_path":"` + filepath.ToSlash(filepath.Join(home, ".ssh/id_rsa")) + `"}}`,
			wantErr: true,
		},
		{
			name:    "file uri in resources/read",
			tool:    "resources/read",
			params:  `{"uri":"file:///etc/passwd"}`,
			wantErr: true,
		},
		{
			name:    "embedded path in shell command",
			tool:    "run_command",
			params:  `{"arguments":{"command":"cat /etc/shadow"}}`,
			wantErr: true,
		},
		{
			name:    "https url ignored",
			tool:    "fetch",
			params:  `{"arguments":{"url":"https://example.com/etc/passwd"}}`,
			wantErr: false,
		},
		{
			name:    "tool glob matches write_file",
			tool:    "write_file",
			params:  `{"arguments":{"path":"/workspace/main.go"}}`,
			wantErr: true,
		},
		{
			name:    "tool glob does not match read_file",
			tool:    "read_file",
			params:  `{"arguments":{"path":"/workspace/main.go"}}`,
			wantErr: false,
		},
		{
			name:    "multiple paths most restrictive wins",
			tool:    "copy_file",
			params:  `{"arguments":{"source":"/tmp/ok.txt","dest":"/etc/cron.d/bad"}}`,
			wantErr: true,
		},
		{
			name:    "no paths in arguments allowed",
			tool:    "get_weather",
			params:  `{"arguments":{"city":"Jakarta"}}`,
			wantErr: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := eng.Check(ctx, "s1", "fs", tc.tool, json.RawMessage(tc.params), nil)
			if tc.wantErr && !errors.Is(err, ErrDenied) {
				t.Fatalf("expected ErrDenied, got %v", err)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("expected nil error, got %v", err)
			}
		})
	}
}

func TestServerOverrideAndHotReload(t *testing.T) {
	cfg := &config.Config{
		Gateway: config.Gateway{
			Security: config.Security{
				Enabled:       boolPtr(true),
				DefaultPermit: config.PermitAllow,
				Rules: []config.SecurityRule{
					{Path: "/etc/**", Permit: config.PermitDeny},
				},
			},
		},
		MCPServers: []config.Server{
			{
				Name: "trusted",
				Security: config.Security{
					Enabled: boolPtr(false),
				},
			},
			{
				Name: "strict",
				Security: config.Security{
					DefaultPermit: config.PermitDeny,
					Rules: []config.SecurityRule{
						{Path: "/tmp/safe/**", Permit: config.PermitAllow},
					},
				},
			},
		},
	}
	eng := NewEngine(cfg)
	ctx := context.Background()

	// trusted server disables security
	if err := eng.Check(ctx, "s1", "trusted", "read_file", json.RawMessage(`{"arguments":{"path":"/etc/passwd"}}`), nil); err != nil {
		t.Fatalf("expected trusted server to bypass security, got %v", err)
	}

	// strict server allows /tmp/safe/** and denies /tmp/other
	if err := eng.Check(ctx, "s1", "strict", "read_file", json.RawMessage(`{"arguments":{"path":"/tmp/safe/a.txt"}}`), nil); err != nil {
		t.Fatalf("expected /tmp/safe/a.txt to be allowed, got %v", err)
	}
	if err := eng.Check(ctx, "s1", "strict", "read_file", json.RawMessage(`{"arguments":{"path":"/tmp/other.txt"}}`), nil); !errors.Is(err, ErrDenied) {
		t.Fatalf("expected /tmp/other.txt to be denied on strict server, got %v", err)
	}

	// Hot-reload: now allow /etc/** globally
	cfg2 := &config.Config{
		Gateway: config.Gateway{
			Security: config.Security{
				Enabled:       boolPtr(true),
				DefaultPermit: config.PermitAllow,
			},
		},
	}
	eng.UpdateConfig(cfg2)
	if err := eng.Check(ctx, "s1", "strict", "read_file", json.RawMessage(`{"arguments":{"path":"/etc/passwd"}}`), nil); err != nil {
		t.Fatalf("expected /etc/passwd allowed after hot-reload, got %v", err)
	}
}
