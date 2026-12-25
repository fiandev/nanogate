package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateEnvKey(t *testing.T) {
	tests := []struct {
		key     string
		wantErr bool
	}{
		{"API_KEY", false},
		{"_PRIVATE_TOKEN", false},
		{"MY_VAR_2", false},
		{"", true},
		{"1INVALID", true},
		{"BAD-NAME", true},
		{"BAD=NAME", true},
		{"BAD\nNAME", true},
		{"BAD NAME", true},
	}
	for _, tc := range tests {
		err := ValidateEnvKey(tc.key)
		if (err != nil) != tc.wantErr {
			t.Errorf("ValidateEnvKey(%q) err=%v, wantErr=%v", tc.key, err, tc.wantErr)
		}
	}
}

func TestUpsertDotEnvAndRoundTrip(t *testing.T) {
	dir := t.TempDir()
	envFile := filepath.Join(dir, ".env")

	// Create new file with secret value.
	if err := UpsertDotEnv(envFile, "FIRST_KEY", "simple"); err != nil {
		t.Fatalf("UpsertDotEnv create: %v", err)
	}
	info, err := os.Stat(envFile)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("file perm = %o, want 0600", perm)
	}

	// Preserve comments and unrelated keys, append special value.
	seed := "# header comment\nexport KEEP_ME=original\nFIRST_KEY=old\n"
	if err := os.WriteFile(envFile, []byte(seed), 0o600); err != nil {
		t.Fatalf("seed write: %v", err)
	}

	specialVal := "val with spaces # not a comment"
	if err := UpsertDotEnv(envFile, "FIRST_KEY", "updated"); err != nil {
		t.Fatalf("UpsertDotEnv update: %v", err)
	}
	if err := UpsertDotEnv(envFile, "SPECIAL_KEY", specialVal); err != nil {
		t.Fatalf("UpsertDotEnv special: %v", err)
	}

	raw, err := os.ReadFile(envFile)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	content := string(raw)
	if !strings.Contains(content, "# header comment") {
		t.Errorf("expected comment preserved, got:\n%s", content)
	}
	if !strings.Contains(content, "export KEEP_ME=original") {
		t.Errorf("expected KEEP_ME preserved, got:\n%s", content)
	}
	if !strings.Contains(content, "FIRST_KEY=updated") {
		t.Errorf("expected FIRST_KEY updated, got:\n%s", content)
	}

	// Round-trip through LoadDotEnv.
	t.Setenv("FIRST_KEY", "")
	t.Setenv("SPECIAL_KEY", "")
	os.Unsetenv("FIRST_KEY")
	os.Unsetenv("SPECIAL_KEY")
	if err := LoadDotEnv(envFile); err != nil {
		t.Fatalf("LoadDotEnv: %v", err)
	}
	if got := os.Getenv("FIRST_KEY"); got != "updated" {
		t.Errorf("FIRST_KEY = %q, want updated", got)
	}
	if got := os.Getenv("SPECIAL_KEY"); got != specialVal {
		t.Errorf("SPECIAL_KEY = %q, want %q", got, specialVal)
	}

	// Reject newline injection.
	if err := UpsertDotEnv(envFile, "BAD_VAL", "line1\nEVIL=1"); err == nil {
		t.Error("expected error for newline in value")
	}
}

func TestResolveEnvWritePath(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "nanogate.yaml")
	cfgDirEnv := filepath.Join(dir, ".env")

	// When no .env exists anywhere in priority list, falls back to config dir.
	if got := ResolveEnvWritePath(cfgPath); got != cfgDirEnv {
		// Might match cwd/.env or ~/.nanogate/.env if those exist in the host env;
		// only assert exact match when we check it's non-empty.
		if got == "" {
			t.Fatalf("ResolveEnvWritePath returned empty string")
		}
	}

	// When config-dir .env exists, it takes top priority.
	if err := os.WriteFile(cfgDirEnv, []byte("A=1\n"), 0o600); err != nil {
		t.Fatalf("write env: %v", err)
	}
	if got := ResolveEnvWritePath(cfgPath); got != cfgDirEnv {
		t.Errorf("ResolveEnvWritePath = %q, want %q", got, cfgDirEnv)
	}
}
