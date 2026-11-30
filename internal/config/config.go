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
}

type Optimization struct {
	IdleTimeoutSeconds int `yaml:"idle_timeout_seconds"`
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
	LazyLoad        *bool             `yaml:"lazy_load"` // default true for stdio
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
	seen := map[string]bool{}
	for i := range c.MCPServers {
		s := &c.MCPServers[i]
		if s.Name == "" || seen[s.Name] {
			return fmt.Errorf("server name missing or duplicated: %q", s.Name)
		}
		seen[s.Name] = true
		switch s.Protocol {
		case "stdio":
			if s.Command == "" {
				return fmt.Errorf("server %s: command required", s.Name)
			}
			for k := range s.Env {
				if strings.TrimSpace(k) == "" {
					return fmt.Errorf("server %s: env name must not be empty", s.Name)
				}
			}
			if s.LazyLoad == nil {
				t := true
				s.LazyLoad = &t
			}
		case "http":
			if s.URL == "" {
				return fmt.Errorf("server %s: url required", s.Name)
			}
			for k := range s.Headers {
				if strings.TrimSpace(k) == "" {
					return fmt.Errorf("server %s: header name must not be empty", s.Name)
				}
			}
			for k := range s.Cookies {
				if strings.TrimSpace(k) == "" {
					return fmt.Errorf("server %s: cookie name must not be empty", s.Name)
				}
			}
		default:
			return fmt.Errorf("server %s: invalid protocol %q", s.Name, s.Protocol)
		}
	}
	return nil
}
