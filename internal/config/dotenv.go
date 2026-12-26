package config

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

var (
	envKeyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	dotenvMu      sync.Mutex
)

// LoadDotEnv reads KEY=VALUE lines from path and sets them in the process
// environment. Variables already set in the environment take precedence.
// A missing file is not an error.
func LoadDotEnv(path string) error {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		k, v, ok := strings.Cut(line, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
			v = v[1 : len(v)-1]
		} else if i := strings.Index(v, " #"); i >= 0 {
			v = strings.TrimSpace(v[:i])
		}
		if _, set := os.LookupEnv(k); !set {
			if err := os.Setenv(k, v); err != nil {
				return err
			}
		}
	}
	return sc.Err()
}

// DefaultEnvPath returns ~/.nanogate/.env.
func DefaultEnvPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".nanogate", ".env")
}

// EnvPaths returns deduplicated candidate .env file paths in load priority order:
// beside cfgPath, current working directory, and ~/.nanogate/.env.
func EnvPaths(cfgPath string) []string {
	var candidates []string
	if cfgPath != "" {
		candidates = append(candidates, filepath.Join(filepath.Dir(cfgPath), ".env"))
	}
	candidates = append(candidates, ".env", DefaultEnvPath())

	seen := make(map[string]bool, len(candidates))
	out := make([]string, 0, len(candidates))
	for _, p := range candidates {
		if p == "" {
			continue
		}
		key := filepath.Clean(p)
		if abs, err := filepath.Abs(key); err == nil {
			key = abs
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, p)
	}
	return out
}

// ResolveEnvWritePath returns the target .env file path for persisting new or
// updated environment variables. It prefers the first existing file from
// EnvPaths(cfgPath); if none exists, it falls back to <dir-of-cfgPath>/.env
// (when cfgPath is set) or DefaultEnvPath().
func ResolveEnvWritePath(cfgPath string) string {
	candidates := EnvPaths(cfgPath)
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	if cfgPath != "" {
		return filepath.Join(filepath.Dir(cfgPath), ".env")
	}
	if def := DefaultEnvPath(); def != "" {
		return def
	}
	return ".env"
}

// ValidateEnvKey checks that key is a valid POSIX environment variable name.
func ValidateEnvKey(key string) error {
	if !envKeyPattern.MatchString(key) {
		return fmt.Errorf("invalid environment variable name %q: must match ^[A-Za-z_][A-Za-z0-9_]*$", key)
	}
	return nil
}

// formatEnvValue formats value so LoadDotEnv round-trips it cleanly.
func formatEnvValue(value string) string {
	if value == "" {
		return ""
	}
	needsQuote := strings.TrimSpace(value) != value ||
		strings.ContainsAny(value, " \t#\"'\\$")
	if !needsQuote {
		return value
	}
	if !strings.ContainsRune(value, '\'') {
		return "'" + value + "'"
	}
	if !strings.ContainsRune(value, '"') {
		return `"` + value + `"`
	}
	return value
}

// UpsertDotEnv atomically inserts or updates KEY=VALUE in path while preserving
// existing comments and unrelated entries. It creates parent directories (0700)
// if missing and writes the file with 0600 permissions.
func UpsertDotEnv(path, key, value string) error {
	if err := ValidateEnvKey(key); err != nil {
		return err
	}
	if strings.ContainsAny(value, "\r\n\x00") {
		return fmt.Errorf("value for %q must not contain newlines or null bytes", key)
	}
	if path == "" {
		return fmt.Errorf("env file path must not be empty")
	}

	dotenvMu.Lock()
	defer dotenvMu.Unlock()

	var lines []string
	raw, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			return err
		}
	} else {
		content := strings.ReplaceAll(string(raw), "\r\n", "\n")
		content = strings.TrimSuffix(content, "\n")
		if content != "" {
			lines = strings.Split(content, "\n")
		}
	}

	entry := key + "=" + formatEnvValue(value)
	replaced := false
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, "export "))
		k, _, ok := strings.Cut(trimmed, "=")
		if ok && strings.TrimSpace(k) == key {
			lines[i] = entry
			replaced = true
			break
		}
	}
	if !replaced {
		lines = append(lines, entry)
	}

	out := strings.Join(lines, "\n") + "\n"
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(dir, ".nanogate-env-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if _, err := tmp.WriteString(out); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		cleanup()
		return err
	}
	return nil
}
