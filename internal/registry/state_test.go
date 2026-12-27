package registry

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fiandev/nanogate/internal/config"
	"github.com/fiandev/nanogate/internal/mcp"
)

func TestDefaultToolsStatePath(t *testing.T) {
	if got := DefaultToolsStatePath(""); got != "" {
		t.Fatalf("DefaultToolsStatePath(\"\") = %q, want empty", got)
	}
	cfgPath := filepath.Join("/tmp", "myconf", "nanogate.yaml")
	want := filepath.Join("/tmp", "myconf", DefaultToolsStateFile)
	if got := DefaultToolsStatePath(cfgPath); got != want {
		t.Fatalf("DefaultToolsStatePath(%q) = %q, want %q", cfgPath, got, want)
	}
}

func TestToolsStateRoundTripAndFingerprint(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, DefaultToolsStateFile)

	// Missing file yields empty state.
	st, err := LoadToolsState(path)
	if err != nil {
		t.Fatalf("LoadToolsState missing: %v", err)
	}
	if len(st.Servers) != 0 {
		t.Fatalf("expected empty servers, got %d", len(st.Servers))
	}

	// Empty file yields empty state.
	if err := os.WriteFile(path, []byte("   \n"), 0o600); err != nil {
		t.Fatalf("write empty state: %v", err)
	}
	st, err = LoadToolsState(path)
	if err != nil {
		t.Fatalf("LoadToolsState empty: %v", err)
	}
	if len(st.Servers) != 0 {
		t.Fatalf("expected empty servers for blank file, got %d", len(st.Servers))
	}

	srv := config.Server{
		Name:     "browser",
		Protocol: "stdio",
		Command:  "npx",
		Args:     []string{"-y", "@playwright/mcp"},
		Env:      map[string]string{"API_KEY": "super-secret-value"},
	}
	caps := mcp.Capabilities{
		Tools: []mcp.Tool{{
			Name:        "navigate",
			Description: "Open URL",
			InputSchema: json.RawMessage(`{"type":"object"}`),
		}},
		Resources: []mcp.Resource{{URI: "res://page", Name: "page"}},
		Prompts:   []mcp.Prompt{{Name: "browse"}},
	}

	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	st.Set(srv, caps, now)
	if err := SaveToolsState(path, st); err != nil {
		t.Fatalf("SaveToolsState: %v", err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read saved state: %v", err)
	}
	if strings.Contains(string(raw), "super-secret-value") {
		t.Fatal("saved tools state leaked secret env value")
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat saved state: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("state file perm = %o, want 0600", perm)
	}

	loaded, err := LoadToolsState(path)
	if err != nil {
		t.Fatalf("LoadToolsState roundtrip: %v", err)
	}
	got, ok := loaded.Get(srv)
	if !ok {
		t.Fatal("expected cached entry for browser")
	}
	if len(got.Tools) != 1 || got.Tools[0].Name != "navigate" {
		t.Fatalf("unexpected tools: %+v", got.Tools)
	}
	if len(got.Resources) != 1 || len(got.Prompts) != 1 {
		t.Fatalf("unexpected caps: %+v", got)
	}

	// Changing args invalidates the cache hash.
	changed := srv
	changed.Args = []string{"-y", "@playwright/mcp", "--headless"}
	if _, ok := loaded.Get(changed); ok {
		t.Fatal("expected cache miss when args changed")
	}

	// Changing only secret env value keeps the same non-secret hash.
	sameShape := srv
	sameShape.Env = map[string]string{"API_KEY": "rotated-secret-value"}
	if _, ok := loaded.Get(sameShape); !ok {
		t.Fatal("expected cache hit when only env value changed")
	}

	// Empty ConfigHash remains readable for backwards compatibility.
	loaded.Servers["legacy"] = ServerStateEntry{Caps: caps}
	legacySrv := config.Server{Name: "legacy", Protocol: "stdio", Command: "echo"}
	if _, ok := loaded.Get(legacySrv); !ok {
		t.Fatal("expected empty ConfigHash entry to match")
	}

	// Prune removes servers no longer configured.
	if !loaded.Prune([]config.Server{srv}) {
		t.Fatal("expected Prune to report removal")
	}
	if _, exists := loaded.Servers["legacy"]; exists {
		t.Fatal("expected legacy server to be pruned")
	}
}

func TestLoadToolsState_Corrupt(t *testing.T) {
	path := filepath.Join(t.TempDir(), DefaultToolsStateFile)
	if err := os.WriteFile(path, []byte("{not-json"), 0o600); err != nil {
		t.Fatalf("write corrupt file: %v", err)
	}
	if _, err := LoadToolsState(path); err == nil {
		t.Fatal("expected error for corrupt tools state JSON")
	}
}
