package registry

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/fiandev/nanogate/internal/config"
	"github.com/fiandev/nanogate/internal/mcp"
)

const (
	// ToolsStateVersion is the current on-disk schema version for cached MCP capabilities.
	ToolsStateVersion = 1
	// DefaultToolsStateFile is the default filename stored alongside nanogate.yaml.
	DefaultToolsStateFile = ".nanogate-tools.json"
)

// DefaultToolsStatePath returns the tools state file path next to configPath.
// When configPath is empty, persistence is disabled and an empty string is returned.
func DefaultToolsStatePath(configPath string) string {
	if configPath == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(configPath), DefaultToolsStateFile)
}

// ToolsState persists discovered MCP tools, resources, and prompts so NanoGate
// can serve list requests without spawning downstream servers until a tool is called.
type ToolsState struct {
	Version   int                         `json:"version"`
	UpdatedAt time.Time                   `json:"updated_at"`
	Servers   map[string]ServerStateEntry `json:"servers"`
}

// ServerStateEntry stores cached capabilities for a single configured logical server.
type ServerStateEntry struct {
	NamespacePrefix string           `json:"namespace_prefix,omitempty"`
	ConfigHash      string           `json:"config_hash,omitempty"`
	Caps            mcp.Capabilities `json:"capabilities"`
	UpdatedAt       time.Time        `json:"updated_at"`
}

// Matches reports whether entry is valid for the given server configuration.
// Entries without a config hash are treated as valid for backwards compatibility.
func (e ServerStateEntry) Matches(s config.Server) bool {
	if e.ConfigHash == "" {
		return true
	}
	return e.ConfigHash == ServerConfigHash(s)
}

// NewToolsState returns an empty initialized ToolsState.
func NewToolsState() *ToolsState {
	return &ToolsState{
		Version: ToolsStateVersion,
		Servers: make(map[string]ServerStateEntry),
	}
}

// Get returns cached capabilities for s if present and matching s's config hash.
func (st *ToolsState) Get(s config.Server) (mcp.Capabilities, bool) {
	if st == nil || st.Servers == nil {
		return mcp.Capabilities{}, false
	}
	entry, ok := st.Servers[s.Name]
	if !ok || !entry.Matches(s) {
		return mcp.Capabilities{}, false
	}
	return cloneCapabilities(entry.Caps), true
}

// GetCached returns cached capabilities for name without checking the config hash.
func (st *ToolsState) GetCached(name string) (mcp.Capabilities, bool) {
	if st == nil || st.Servers == nil {
		return mcp.Capabilities{}, false
	}
	entry, ok := st.Servers[name]
	if !ok {
		return mcp.Capabilities{}, false
	}
	return cloneCapabilities(entry.Caps), true
}

// Set stores a detached copy of caps for s.
func (st *ToolsState) Set(s config.Server, caps mcp.Capabilities, now time.Time) {
	if st.Servers == nil {
		st.Servers = make(map[string]ServerStateEntry)
	}
	ts := now.UTC()
	if st.Version == 0 {
		st.Version = ToolsStateVersion
	}
	st.UpdatedAt = ts
	st.Servers[s.Name] = ServerStateEntry{
		NamespacePrefix: s.NamespacePrefix,
		ConfigHash:      ServerConfigHash(s),
		Caps:            cloneCapabilities(caps),
		UpdatedAt:       ts,
	}
}

// Delete removes name from the state if present.
func (st *ToolsState) Delete(name string) {
	if st == nil || st.Servers == nil {
		return
	}
	delete(st.Servers, name)
}

// Prune drops entries for servers that are no longer present in active.
func (st *ToolsState) Prune(active []config.Server) bool {
	if st == nil || len(st.Servers) == 0 {
		return false
	}
	keep := make(map[string]struct{}, len(active))
	for _, s := range active {
		keep[s.Name] = struct{}{}
	}
	removed := false
	for name := range st.Servers {
		if _, ok := keep[name]; !ok {
			delete(st.Servers, name)
			removed = true
		}
	}
	return removed
}

type serverFingerprint struct {
	Protocol        string                `json:"protocol"`
	Command         string                `json:"command,omitempty"`
	Args            []string              `json:"args,omitempty"`
	URL             string                `json:"url,omitempty"`
	NamespacePrefix string                `json:"namespace_prefix,omitempty"`
	EnvKeys         []string              `json:"env_keys,omitempty"`
	Instances       []instanceFingerprint `json:"instances,omitempty"`
}

type instanceFingerprint struct {
	Name     string   `json:"name"`
	Protocol string   `json:"protocol"`
	Command  string   `json:"command,omitempty"`
	Args     []string `json:"args,omitempty"`
	URL      string   `json:"url,omitempty"`
	EnvKeys  []string `json:"env_keys,omitempty"`
}

// ServerConfigHash returns a SHA-256 fingerprint of s's non-secret endpoint
// identity so changes to command, args, URL, or pool topology invalidate cache
// without persisting secret env/header/token values.
func ServerConfigHash(s config.Server) string {
	fp := serverFingerprint{
		Protocol:        s.Protocol,
		Command:         s.Command,
		Args:            s.Args,
		URL:             s.URL,
		NamespacePrefix: s.NamespacePrefix,
		EnvKeys:         sortedMapKeys(s.Env),
	}
	if len(s.Instances) > 0 {
		insts := s.ResolvedInstances()
		fp.Instances = make([]instanceFingerprint, len(insts))
		for i, inst := range insts {
			fp.Instances[i] = instanceFingerprint{
				Name:     inst.Name,
				Protocol: inst.Protocol,
				Command:  inst.Command,
				Args:     inst.Args,
				URL:      inst.URL,
				EnvKeys:  sortedMapKeys(inst.Env),
			}
		}
	}
	raw, _ := json.Marshal(fp)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func sortedMapKeys(m map[string]string) []string {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// LoadToolsState reads persisted tools state from path. Missing or empty files
// yield an empty ToolsState without error.
func LoadToolsState(path string) (*ToolsState, error) {
	if path == "" {
		return NewToolsState(), nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return NewToolsState(), nil
		}
		return nil, fmt.Errorf("read tools state %q: %w", path, err)
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return NewToolsState(), nil
	}
	var st ToolsState
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, fmt.Errorf("parse tools state %q: %w", path, err)
	}
	if st.Version == 0 {
		st.Version = ToolsStateVersion
	}
	if st.Servers == nil {
		st.Servers = make(map[string]ServerStateEntry)
	}
	return &st, nil
}

// SaveToolsState atomically writes st to path with 0600 permissions.
func SaveToolsState(path string, st *ToolsState) error {
	if path == "" {
		return errors.New("tools state path must not be empty")
	}
	if st == nil {
		st = NewToolsState()
	}
	if st.Version == 0 {
		st.Version = ToolsStateVersion
	}
	if st.Servers == nil {
		st.Servers = make(map[string]ServerStateEntry)
	}
	if st.UpdatedAt.IsZero() {
		st.UpdatedAt = time.Now().UTC()
	}

	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("encode tools state: %w", err)
	}
	raw = append(raw, '\n')

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create tools state dir %q: %w", dir, err)
	}

	tmp, err := os.CreateTemp(dir, ".nanogate-tools-*")
	if err != nil {
		return fmt.Errorf("create temp tools state: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		cleanup()
		return fmt.Errorf("chmod temp tools state: %w", err)
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		cleanup()
		return fmt.Errorf("write temp tools state: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		cleanup()
		return fmt.Errorf("sync temp tools state: %w", err)
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return fmt.Errorf("close temp tools state: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		cleanup()
		return fmt.Errorf("commit tools state %q: %w", path, err)
	}
	return nil
}
