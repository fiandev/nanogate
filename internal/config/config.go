// Package config loads and validates nanogate.yaml

package config

import (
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
	NorthboundProtocol string       `yaml:"northbound_protocol"` // stdio | http
	Listen             string       `yaml:"listen"`              // for http
	AuthToken          string       `yaml:"auth_token"`          // Bearer/API key for http
	Optimization       Optimization `yaml:"optimization"`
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

// Load reads the file, expands ${ENV} vars, and validates.
func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config %q: %w", path, err)
	}
	var cfg Config
	if err := yaml.Unmarshal([]byte(os.ExpandEnv(string(raw))), &cfg); err != nil {
		return nil, fmt.Errorf("parse config %q: %w", path, err)
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func (c *Config) Validate() error {
	if p := c.Gateway.NorthboundProtocol; p == "" {
		c.Gateway.NorthboundProtocol = "stdio"
	} else if p != "stdio" && p != "http" {
		return fmt.Errorf("invalid northbound_protocol %q", p)
	}
	if c.Gateway.NorthboundProtocol == "http" && c.Gateway.Listen == "" {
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
