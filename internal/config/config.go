// Package config loads and validates gateway-config.yaml (PRD §6).
package config

import (
	"fmt"
	"os"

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
	Name            string   `yaml:"name"`
	Protocol        string   `yaml:"protocol"` // stdio | http
	Command         string   `yaml:"command"`
	Args            []string `yaml:"args"`
	URL             string   `yaml:"url"`
	AuthToken       string   `yaml:"auth_token"`
	NamespacePrefix string   `yaml:"namespace_prefix"`
	LazyLoad        *bool    `yaml:"lazy_load"` // default true for stdio
}

// Load reads the file, expands ${ENV} vars, and validates.
func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var cfg Config
	if err := yaml.Unmarshal([]byte(os.ExpandEnv(string(raw))), &cfg); err != nil {
		return nil, err
	}
	return &cfg, cfg.Validate()
}

func (c *Config) Validate() error {
	if p := c.Gateway.NorthboundProtocol; p == "" {
		c.Gateway.NorthboundProtocol = "stdio"
	} else if p != "stdio" && p != "http" {
		return fmt.Errorf("invalid northbound_protocol %q", p)
	}
	seen := map[string]bool{}
	for _, s := range c.MCPServers {
		if s.Name == "" || seen[s.Name] {
			return fmt.Errorf("server name missing or duplicated: %q", s.Name)
		}
		seen[s.Name] = true
		switch s.Protocol {
		case "stdio":
			if s.Command == "" {
				return fmt.Errorf("server %s: command required", s.Name)
			}
		case "http":
			if s.URL == "" {
				return fmt.Errorf("server %s: url required", s.Name)
			}
		default:
			return fmt.Errorf("server %s: invalid protocol %q", s.Name, s.Protocol)
		}
	}
	return nil
}
