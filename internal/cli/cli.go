// Package cli renders startup status and connection snippets to an io.Writer.
package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/fiandev/nanogate/internal/config"
)

// ServerStatus describes a downstream MCP server's probe/startup state.
type ServerStatus struct {
	Name      string
	Protocol  string
	Ready     bool
	Cached    bool
	Tools     int
	Resources int
	Prompts   int
	Err       error
}

// StartupInfo holds the gateway configuration and downstream statuses to render.
type StartupInfo struct {
	ConfigPath string
	Config     *config.Config
	Statuses   []ServerStatus
	Executable string // optional override; defaults to os.Executable()
}

// RenderStartup writes the gateway startup summary strictly to w (never os.Stdout).
func RenderStartup(w io.Writer, info StartupInfo) {
	if w == nil || info.Config == nil {
		return
	}

	proto := info.Config.Gateway.Protocol
	if proto == "" {
		proto = "stdio"
	}

	idle := "disabled"
	if sec := info.Config.Gateway.Optimization.IdleTimeoutSeconds; sec > 0 {
		idle = fmt.Sprintf("%ds", sec)
	}

	fmt.Fprintln(w, "NanoGate MCP Gateway")
	fmt.Fprintf(w, "  Config:       %s\n", info.ConfigPath)
	fmt.Fprintf(w, "  Protocol:     %s\n", proto)
	fmt.Fprintf(w, "  Idle timeout: %s\n", idle)

	fmt.Fprintln(w, "\nDownstream Servers:")
	if len(info.Statuses) == 0 {
		fmt.Fprintln(w, "  (none)")
	} else {
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "  SERVER\tPROTOCOL\tSTATUS\tTOOLS\tRESOURCES\tPROMPTS")
		for _, s := range info.Statuses {
			status := "ready"
			if s.Ready && s.Cached {
				status = "ready (cached)"
			}
			if !s.Ready {
				if s.Err != nil {
					status = "error: " + s.Err.Error()
				} else {
					status = "failed"
				}
			}
			fmt.Fprintf(tw, "  %s\t%s\t%s\t%d\t%d\t%d\n",
				s.Name, s.Protocol, status, s.Tools, s.Resources, s.Prompts)
		}
		_ = tw.Flush()
	}

	switch proto {
	case "http":
		baseURL := formatBaseURL(info.Config.Gateway.Listen)
		authStatus := "open (no auth_token)"
		if strings.TrimSpace(info.Config.Gateway.AuthToken) != "" {
			authStatus = "Bearer required"
		}
		fmt.Fprintln(w, "\nNorthbound HTTP:")
		fmt.Fprintf(w, "  Base URL:  %s\n", baseURL)
		fmt.Fprintf(w, "  Endpoints: %s/mcp, %s/sse, %s/message, %s/health\n", baseURL, baseURL, baseURL, baseURL)
		fmt.Fprintf(w, "  Auth:      %s\n", authStatus)
	case "stdio":
		exe := info.Executable
		if exe == "" {
			if p, err := os.Executable(); err == nil && p != "" {
				exe = p
			} else {
				exe = "nanogate"
			}
		}
		cfgPath := info.ConfigPath
		if cfgPath != "" {
			if abs, err := filepath.Abs(cfgPath); err == nil {
				cfgPath = abs
			}
		}
		snippet := struct {
			MCPServers map[string]struct {
				Command string   `json:"command"`
				Args    []string `json:"args"`
			} `json:"mcpServers"`
		}{
			MCPServers: map[string]struct {
				Command string   `json:"command"`
				Args    []string `json:"args"`
			}{
				"nanogate": {
					Command: exe,
					Args:    []string{"-config", cfgPath},
				},
			},
		}
		raw, _ := json.MarshalIndent(snippet, "", "  ")
		fmt.Fprintln(w, "\nClient Config (Claude Desktop / Cursor):")
		fmt.Fprintln(w, string(raw))
	}
}

func formatBaseURL(listen string) string {
	if listen == "" {
		listen = ":8080"
	}
	if strings.HasPrefix(listen, "http://") || strings.HasPrefix(listen, "https://") {
		return strings.TrimRight(listen, "/")
	}
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "http://" + listen
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "localhost"
	}
	return fmt.Sprintf("http://%s:%s", host, port)
}
