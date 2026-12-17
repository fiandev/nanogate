package tokensaver

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/fiandev/nanogate/internal/config"
)

const (
	// EnvTelemetryDisabled is the official rtk environment variable that
	// disables all telemetry regardless of local config files.
	EnvTelemetryDisabled = "RTK_TELEMETRY_DISABLED"
)

var ansiCSIRe = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

// Manager coordinates the rtk binary lifecycle, enforces telemetry opt-out,
// and compacts MCP tool call text payloads.
type Manager struct {
	cfg        config.TokenSaver
	logger     *slog.Logger
	downloader *Downloader

	mu        sync.RWMutex
	binPath   string
	configDir string
	ready     bool
}

// NewManager constructs a token-saver Manager from cfg.
func NewManager(cfg config.TokenSaver, logger *slog.Logger) *Manager {
	if logger == nil {
		logger = slog.Default()
	}
	return &Manager{
		cfg:        cfg,
		logger:     logger,
		downloader: NewDownloader(logger),
	}
}

// SetDownloader overrides the Downloader (primarily for tests).
func (m *Manager) SetDownloader(d *Downloader) {
	if d != nil {
		m.downloader = d
	}
}

// Init ensures the rtk binary is available (downloading if configured) and
// guarantees opt-in telemetry is disabled.
func (m *Manager) Init(ctx context.Context) error {
	if !m.cfg.Enabled {
		return nil
	}

	binPath, err := m.resolveBinaryPath()
	if err != nil {
		return err
	}
	cfgDir, err := m.resolveConfigDir()
	if err != nil {
		return err
	}

	if m.cfg.IsAutoDownload() {
		installed, err := m.downloader.EnsureBinary(ctx, DownloadOptions{
			Edition:    m.cfg.Edition,
			Version:    m.cfg.Version,
			BinaryPath: binPath,
		})
		if err != nil {
			// Fault isolation: log warning and fall back to built-in compaction
			// or any pre-existing rtk on PATH rather than failing gateway boot.
			m.logger.Warn("rtk auto-download failed; falling back to built-in compaction", "error", err)
			if lp, lookErr := exec.LookPath("rtk"); lookErr == nil {
				binPath = lp
			} else {
				binPath = ""
			}
		} else {
			binPath = installed
		}
	} else if _, err := os.Stat(binPath); err != nil {
		if lp, lookErr := exec.LookPath("rtk"); lookErr == nil {
			binPath = lp
		} else {
			binPath = ""
		}
	}

	if err := EnsureTelemetryDisabled(ctx, binPath, cfgDir); err != nil {
		m.logger.Warn("failed to enforce rtk telemetry off", "error", err)
	}

	m.mu.Lock()
	m.binPath = binPath
	m.configDir = cfgDir
	m.ready = true
	m.mu.Unlock()

	m.logger.Info("token saver initialized",
		"provider", m.cfg.Provider,
		"edition", m.cfg.Edition,
		"rtk_binary", binPath,
		"telemetry", "disabled",
	)
	return nil
}

// BinaryPath returns the resolved rtk binary path, or "" if unavailable.
func (m *Manager) BinaryPath() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.binPath
}

// ConfigDir returns the isolated XDG_CONFIG_HOME used for rtk's config.toml.
func (m *Manager) ConfigDir() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.configDir
}

// ChildEnv returns extra environment variables ("KEY=VALUE") for stdio child
// processes so they can invoke rtk directly with telemetry guaranteed OFF.
func (m *Manager) ChildEnv(currentPath string) []string {
	if !m.cfg.Enabled {
		return nil
	}

	m.mu.RLock()
	binPath := m.binPath
	cfgDir := m.configDir
	m.mu.RUnlock()

	env := []string{
		EnvTelemetryDisabled + "=1",
	}
	if cfgDir != "" {
		env = append(env, "XDG_CONFIG_HOME="+cfgDir)
	}
	if binPath != "" {
		binDir := filepath.Dir(binPath)
		if currentPath != "" {
			env = append(env, "PATH="+binDir+string(os.PathListSeparator)+currentPath)
		} else {
			env = append(env, "PATH="+binDir)
		}
	}
	return env
}

// CompactResult implements response-level token saving on MCP tools/call results.
// It strips ANSI escape sequences and collapses redundant whitespace in text
// content blocks above min_bytes, returning the original result unchanged if
// compaction is disabled, inapplicable, or yields no savings.
func (m *Manager) CompactResult(ctx context.Context, _ string, result json.RawMessage) json.RawMessage {
	if !m.cfg.Enabled || len(result) == 0 || ctx.Err() != nil {
		return result
	}

	var payload map[string]json.RawMessage
	if err := json.Unmarshal(result, &payload); err != nil {
		return result
	}
	rawContent, ok := payload["content"]
	if !ok {
		return result
	}

	var items []map[string]any
	if err := json.Unmarshal(rawContent, &items); err != nil {
		return result
	}

	minBytes := m.cfg.MinBytes
	if minBytes <= 0 {
		minBytes = 512
	}

	changed := false
	for _, item := range items {
		typ, _ := item["type"].(string)
		if typ != "text" {
			continue
		}
		text, ok := item["text"].(string)
		if !ok || len(text) < minBytes {
			continue
		}
		compacted := CompactText(text)
		if len(compacted) < len(text) {
			item["text"] = compacted
			changed = true
		}
	}
	if !changed {
		return result
	}

	newContent, err := json.Marshal(items)
	if err != nil {
		return result
	}
	payload["content"] = newContent
	out, err := json.Marshal(payload)
	if err != nil || len(out) >= len(result) {
		return result
	}
	return out
}

// CompactText strips ANSI CSI sequences, normalizes CRLF, trims trailing
// horizontal whitespace per line, and collapses 3+ consecutive newlines to 2.
func CompactText(s string) string {
	s = ansiCSIRe.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "\r\n", "\n")

	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	emptyRun := 0
	for _, line := range lines {
		trimmed := strings.TrimRight(line, " \t")
		if trimmed == "" {
			emptyRun++
			if emptyRun > 2 {
				continue
			}
		} else {
			emptyRun = 0
		}
		out = append(out, trimmed)
	}
	return strings.TrimRight(strings.Join(out, "\n"), "\n")
}

// EnsureTelemetryDisabled writes <xdgConfigHome>/rtk/config.toml with
// [telemetry]\nenabled = false and, if binPath is executable, invokes
// `rtk telemetry disable` with RTK_TELEMETRY_DISABLED=1.
func EnsureTelemetryDisabled(ctx context.Context, binPath, xdgConfigHome string) error {
	if xdgConfigHome == "" {
		return fmt.Errorf("config dir must not be empty")
	}
	rtkDir := filepath.Join(xdgConfigHome, "rtk")
	if err := os.MkdirAll(rtkDir, 0o755); err != nil {
		return fmt.Errorf("create rtk config dir %s: %w", rtkDir, err)
	}

	cfgPath := filepath.Join(rtkDir, "config.toml")
	if err := writeTelemetryDisabledTOML(cfgPath); err != nil {
		return err
	}

	if binPath == "" {
		return nil
	}
	if _, err := os.Stat(binPath); err != nil {
		return nil
	}

	runCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	cmd := exec.CommandContext(runCtx, binPath, "telemetry", "disable")
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + xdgConfigHome,
		"XDG_CONFIG_HOME=" + xdgConfigHome,
		EnvTelemetryDisabled + "=1",
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("rtk telemetry disable: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func writeTelemetryDisabledTOML(cfgPath string) error {
	existing, err := os.ReadFile(cfgPath)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("read %s: %w", cfgPath, err)
	}

	content := string(existing)
	if strings.Contains(content, "[telemetry]") {
		lines := strings.Split(content, "\n")
		inTelemetry := false
		replaced := false
		for i, line := range lines {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
				if inTelemetry && !replaced {
					lines[i] = "enabled = false\n" + line
					replaced = true
				}
				inTelemetry = trimmed == "[telemetry]"
				continue
			}
			if inTelemetry && strings.HasPrefix(trimmed, "enabled") {
				lines[i] = "enabled = false"
				replaced = true
			}
		}
		if inTelemetry && !replaced {
			lines = append(lines, "enabled = false")
		}
		content = strings.Join(lines, "\n")
	} else {
		if content != "" && !strings.HasSuffix(content, "\n") {
			content += "\n"
		}
		content += "[telemetry]\nenabled = false\n"
	}

	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		return fmt.Errorf("write %s: %w", cfgPath, err)
	}
	return nil
}

func (m *Manager) resolveBinaryPath() (string, error) {
	if m.cfg.BinaryPath != "" {
		return m.cfg.BinaryPath, nil
	}
	cacheDir, err := os.UserCacheDir()
	if err != nil {
		cacheDir = os.TempDir()
	}
	name := "rtk"
	if runtime.GOOS == "windows" {
		name = "rtk.exe"
	}
	return filepath.Join(cacheDir, "nanogate", "bin", name), nil
}

func (m *Manager) resolveConfigDir() (string, error) {
	if m.cfg.ConfigDir != "" {
		return m.cfg.ConfigDir, nil
	}
	cacheDir, err := os.UserCacheDir()
	if err != nil {
		cacheDir = os.TempDir()
	}
	return filepath.Join(cacheDir, "nanogate", "rtk-config"), nil
}
