// Package config loads and validates nanogate.yaml

package config

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Gateway    Gateway  `yaml:"gateway"`
	MCPServers []Server `yaml:"mcp_servers"`
}

type Gateway struct {
	Protocol     string       `yaml:"protocol"`   // stdio | http
	Listen       string       `yaml:"listen"`     // for http
	AuthToken    string       `yaml:"auth_token"` // Bearer/API key for http
	Optimization Optimization `yaml:"optimization"`
	Security     Security     `yaml:"security,omitempty"`
}

const (
	PermitAllow     = "allow"
	PermitAsk       = "ask"
	PermitAlwaysAsk = "always-ask"
	PermitDeny      = "deny"
)

// SecurityRule defines a path-based tool-calling permission rule.
type SecurityRule struct {
	Path   string   `yaml:"path"`
	Permit string   `yaml:"permit"`          // allow | ask | always-ask | deny
	Tools  []string `yaml:"tools,omitempty"` // optional tool name glob(s); empty matches all tools
}

// Security configures path-based access control for tool calls.
type Security struct {
	Enabled           *bool          `yaml:"enabled,omitempty"`
	DefaultPermit     string         `yaml:"default_permit,omitempty"` // allow (default) | ask | always-ask | deny
	AskTimeoutSeconds int            `yaml:"ask_timeout_seconds,omitempty"`
	Rules             []SecurityRule `yaml:"rules,omitempty"`
}

// IsEnabled reports whether security enforcement is enabled.
func (s Security) IsEnabled() bool {
	if s.Enabled != nil {
		return *s.Enabled
	}
	return len(s.Rules) > 0 || s.DefaultPermit != ""
}

type Optimization struct {
	IdleTimeoutSeconds int        `yaml:"idle_timeout_seconds"`
	TokenSaver         TokenSaver `yaml:"token_saver,omitempty"`
}

// TokenSaver configures optional response compaction and managed CLI token-saving tools (e.g. rtk).
type TokenSaver struct {
	Enabled      bool   `yaml:"enabled"`
	Provider     string `yaml:"provider,omitempty"`      // "rtk" (default)
	AutoDownload *bool  `yaml:"auto_download,omitempty"` // default true when enabled
	Edition      string `yaml:"edition,omitempty"`       // "oss" (default, Apache-2.0) | "standard"
	Version      string `yaml:"version,omitempty"`       // "latest" (default) or tag e.g. "v1.4.0"
	BinaryPath   string `yaml:"binary_path,omitempty"`   // optional override path for rtk binary
	ConfigDir    string `yaml:"config_dir,omitempty"`    // optional override dir for rtk config.toml
	MinBytes     int    `yaml:"min_bytes,omitempty"`     // minimum text payload size in bytes (default 512)
	TimeoutMs    int    `yaml:"timeout_ms,omitempty"`    // per-operation timeout in ms (default 2000)
	Telemetry    bool   `yaml:"telemetry,omitempty"`     // must remain false; opt-in telemetry is always disabled
}

// IsAutoDownload reports whether missing token-saver binaries should be downloaded automatically.
func (t TokenSaver) IsAutoDownload() bool {
	if t.AutoDownload != nil {
		return *t.AutoDownload
	}
	return t.Enabled
}

const (
	StrategyRoundRobin   = "round_robin"
	StrategyLeastLatency = "least_latency"
)

type HealthCheck struct {
	FailureThreshold int `yaml:"failure_threshold"`
	CooldownSeconds  int `yaml:"cooldown_seconds"`
	IntervalSeconds  int `yaml:"interval_seconds"`
}

type Instance struct {
	Name      string            `yaml:"name"`
	Protocol  string            `yaml:"protocol"` // stdio | http
	Command   string            `yaml:"command"`
	Args      []string          `yaml:"args"`
	Env       map[string]string `yaml:"env"`
	URL       string            `yaml:"url"`
	AuthToken string            `yaml:"auth_token"`
	Headers   map[string]string `yaml:"headers"`
	Cookies   map[string]string `yaml:"cookies"`
	LazyLoad  *bool             `yaml:"lazy_load"`
}

type Server struct {
	Name            string            `yaml:"name"`
	Protocol        string            `yaml:"protocol"` // stdio | http
	Command         string            `yaml:"command"`
	Args            []string          `yaml:"args"`
	Env             map[string]string `yaml:"env"`
	URL             string            `yaml:"url"`
	AuthToken       string            `yaml:"auth_token"`
	Headers         map[string]string `yaml:"headers"`
	Cookies         map[string]string `yaml:"cookies"`
	NamespacePrefix string            `yaml:"namespace_prefix"`
	LazyLoad        *bool             `yaml:"lazy_load"`          // default true for stdio
	Strategy        string            `yaml:"strategy,omitempty"` // round_robin (default) | least_latency
	HealthCheck     HealthCheck       `yaml:"health_check,omitempty"`
	Security        Security          `yaml:"security,omitempty"`
	Instances       []Instance        `yaml:"instances,omitempty"`
}

// EffectiveStrategy returns the normalized selection strategy for s, defaulting
// to round_robin when unset.
func (s Server) EffectiveStrategy() string {
	switch strings.ToLower(strings.TrimSpace(s.Strategy)) {
	case "", "round_robin", "round-robin":
		return StrategyRoundRobin
	case "least_latency", "least-latency":
		return StrategyLeastLatency
	default:
		return s.Strategy
	}
}

// EffectiveHealthCheck returns s.HealthCheck with defaults applied for unset
// fields (failure_threshold=1, cooldown_seconds=30).
func (s Server) EffectiveHealthCheck() HealthCheck {
	hc := s.HealthCheck
	if hc.FailureThreshold <= 0 {
		hc.FailureThreshold = 1
	}
	if hc.CooldownSeconds <= 0 {
		hc.CooldownSeconds = 30
	}
	return hc
}

// IsPool reports whether the server defines a pool of multiple instances.
func (s Server) IsPool() bool {
	return len(s.Instances) > 0
}

// ResolvedInstances expands s into concrete per-instance Server definitions
// suitable for registering with child.Manager. For single-instance servers
// (len(Instances) == 0), it returns []Server{s} unchanged.
func (s Server) ResolvedInstances() []Server {
	if len(s.Instances) == 0 {
		return []Server{s}
	}
	out := make([]Server, len(s.Instances))
	for i, inst := range s.Instances {
		instName := inst.Name
		if instName == "" {
			instName = fmt.Sprintf("%d", i)
		}
		resolved := Server{
			Name:            s.Name + "/" + instName,
			Protocol:        firstNonEmpty(inst.Protocol, s.Protocol),
			Command:         firstNonEmpty(inst.Command, s.Command),
			Args:            inst.Args,
			Env:             inst.Env,
			URL:             firstNonEmpty(inst.URL, s.URL),
			AuthToken:       firstNonEmpty(inst.AuthToken, s.AuthToken),
			Headers:         inst.Headers,
			Cookies:         inst.Cookies,
			NamespacePrefix: s.NamespacePrefix,
			LazyLoad:        inst.LazyLoad,
		}
		if len(resolved.Args) == 0 && len(s.Args) > 0 {
			resolved.Args = s.Args
		}
		if len(resolved.Env) == 0 && len(s.Env) > 0 {
			resolved.Env = s.Env
		}
		if len(resolved.Headers) == 0 && len(s.Headers) > 0 {
			resolved.Headers = s.Headers
		}
		if len(resolved.Cookies) == 0 && len(s.Cookies) > 0 {
			resolved.Cookies = s.Cookies
		}
		if resolved.LazyLoad == nil {
			resolved.LazyLoad = s.LazyLoad
		}
		if resolved.LazyLoad == nil && resolved.Protocol == "stdio" {
			t := true
			resolved.LazyLoad = &t
		}
		out[i] = resolved
	}
	return out
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// IsLazyLoad returns whether the server should be lazily spawned.
// Defaults to true for stdio servers and false for http servers when unset.
func (s Server) IsLazyLoad() bool {
	if s.LazyLoad != nil {
		return *s.LazyLoad
	}
	return s.Protocol == "stdio"
}

// parseError marks YAML parse failures so Load can re-attach the file path
// without changing Parse's error message for callers that only have bytes.
type parseError struct{ err error }

func (e *parseError) Error() string { return "parse config: " + e.err.Error() }
func (e *parseError) Unwrap() error { return e.err }

// Parse expands ${ENV} vars in data, unmarshals YAML, and validates the result.
// It is the read-independent counterpart of Load, used by config file watchers.
func Parse(data []byte) (*Config, error) {
	var cfg Config
	if err := yaml.Unmarshal([]byte(os.ExpandEnv(string(data))), &cfg); err != nil {
		return nil, &parseError{err: err}
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// Load reads the file, expands ${ENV} vars, and validates.
func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config %q: %w", path, err)
	}
	cfg, err := Parse(raw)
	if err != nil {
		var pe *parseError
		if errors.As(err, &pe) {
			return nil, fmt.Errorf("parse config %q: %w", path, pe.err)
		}
		return nil, err
	}
	return cfg, nil
}

func (c *Config) Validate() error {
	if p := c.Gateway.Protocol; p == "" {
		c.Gateway.Protocol = "stdio"
	} else if p != "stdio" && p != "http" {
		return fmt.Errorf("invalid protocol %q", p)
	}
	if c.Gateway.Protocol == "http" && c.Gateway.Listen == "" {
		c.Gateway.Listen = ":8080"
	}
	if c.Gateway.Optimization.IdleTimeoutSeconds <= 0 {
		c.Gateway.Optimization.IdleTimeoutSeconds = 300
	}
	if err := validateTokenSaver(&c.Gateway.Optimization.TokenSaver); err != nil {
		return err
	}
	if err := validateSecurity("gateway.security", &c.Gateway.Security, true); err != nil {
		return err
	}
	seen := map[string]bool{}
	for i := range c.MCPServers {
		s := &c.MCPServers[i]
		if s.Name == "" || seen[s.Name] {
			return fmt.Errorf("server name missing or duplicated: %q", s.Name)
		}
		seen[s.Name] = true

		switch strings.ToLower(strings.TrimSpace(s.Strategy)) {
		case "", "round_robin", "round-robin", "least_latency", "least-latency":
		default:
			return fmt.Errorf("server %s: invalid strategy %q", s.Name, s.Strategy)
		}

		if s.HealthCheck.FailureThreshold < 0 {
			return fmt.Errorf("server %s: health_check.failure_threshold must be >= 0", s.Name)
		}
		if s.HealthCheck.CooldownSeconds < 0 {
			return fmt.Errorf("server %s: health_check.cooldown_seconds must be >= 0", s.Name)
		}
		if s.HealthCheck.IntervalSeconds < 0 {
			return fmt.Errorf("server %s: health_check.interval_seconds must be >= 0", s.Name)
		}
		if err := validateSecurity(fmt.Sprintf("server %s.security", s.Name), &s.Security, false); err != nil {
			return err
		}

		if len(s.Instances) == 0 {
			if err := validateEndpoint(s.Name, s); err != nil {
				return err
			}
			continue
		}

		seenInst := make(map[string]bool, len(s.Instances))
		resolved := s.ResolvedInstances()
		for j := range resolved {
			inst := &resolved[j]
			if seenInst[inst.Name] {
				return fmt.Errorf("server %s: duplicate instance name %q", s.Name, inst.Name)
			}
			seenInst[inst.Name] = true
			if err := validateEndpoint(inst.Name, inst); err != nil {
				return err
			}
			if s.Instances[j].LazyLoad == nil && s.LazyLoad == nil && inst.Protocol == "stdio" {
				t := true
				s.Instances[j].LazyLoad = &t
			}
		}
	}
	return nil
}

func validateTokenSaver(ts *TokenSaver) error {
	if !ts.Enabled {
		return nil
	}
	if ts.Telemetry {
		return errors.New("token_saver.telemetry must be false (opt-in telemetry is disabled by policy)")
	}
	switch strings.ToLower(strings.TrimSpace(ts.Provider)) {
	case "", "rtk":
		ts.Provider = "rtk"
	default:
		return fmt.Errorf("invalid token_saver.provider %q", ts.Provider)
	}
	switch strings.ToLower(strings.TrimSpace(ts.Edition)) {
	case "", "oss":
		ts.Edition = "oss"
	case "standard":
		ts.Edition = "standard"
	default:
		return fmt.Errorf("invalid token_saver.edition %q", ts.Edition)
	}
	if strings.TrimSpace(ts.Version) == "" {
		ts.Version = "latest"
	}
	if ts.AutoDownload == nil {
		t := true
		ts.AutoDownload = &t
	}
	if ts.MinBytes <= 0 {
		ts.MinBytes = 512
	}
	if ts.TimeoutMs <= 0 {
		ts.TimeoutMs = 2000
	}
	return nil
}

func validateSecurity(scope string, sec *Security, isGateway bool) error {
	if sec.AskTimeoutSeconds < 0 {
		return fmt.Errorf("%s: ask_timeout_seconds must be >= 0", scope)
	}
	if dp := strings.ToLower(strings.TrimSpace(sec.DefaultPermit)); dp != "" {
		if !isValidPermit(dp) {
			return fmt.Errorf("%s: invalid default_permit %q (must be allow, ask, always-ask, or deny)", scope, sec.DefaultPermit)
		}
		sec.DefaultPermit = dp
	} else if isGateway && sec.IsEnabled() {
		sec.DefaultPermit = PermitAllow
	}
	if isGateway && sec.IsEnabled() && sec.AskTimeoutSeconds == 0 {
		sec.AskTimeoutSeconds = 60
	}
	for i := range sec.Rules {
		r := &sec.Rules[i]
		r.Path = strings.TrimSpace(r.Path)
		if r.Path == "" {
			return fmt.Errorf("%s: rule[%d].path must not be empty", scope, i)
		}
		p := strings.ToLower(strings.TrimSpace(r.Permit))
		if !isValidPermit(p) {
			return fmt.Errorf("%s: rule[%d].permit %q is invalid (must be allow, ask, always-ask, or deny)", scope, i, r.Permit)
		}
		r.Permit = p
		for j := range r.Tools {
			r.Tools[j] = strings.TrimSpace(r.Tools[j])
		}
	}
	return nil
}

func isValidPermit(p string) bool {
	switch p {
	case PermitAllow, PermitAsk, PermitAlwaysAsk, PermitDeny:
		return true
	default:
		return false
	}
}

func validateEndpoint(label string, s *Server) error {
	switch s.Protocol {
	case "stdio":
		if s.Command == "" {
			return fmt.Errorf("server %s: command required", label)
		}
		for k := range s.Env {
			if strings.TrimSpace(k) == "" {
				return fmt.Errorf("server %s: env name must not be empty", label)
			}
		}
		if s.LazyLoad == nil {
			t := true
			s.LazyLoad = &t
		}
	case "http":
		if s.URL == "" {
			return fmt.Errorf("server %s: url required", label)
		}
		for k := range s.Headers {
			if strings.TrimSpace(k) == "" {
				return fmt.Errorf("server %s: header name must not be empty", label)
			}
		}
		for k := range s.Cookies {
			if strings.TrimSpace(k) == "" {
				return fmt.Errorf("server %s: cookie name must not be empty", label)
			}
		}
	default:
		return fmt.Errorf("server %s: invalid protocol %q", label, s.Protocol)
	}
	return nil
}
