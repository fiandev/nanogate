// Package southbound connects to child MCPs over stdio or HTTP/SSE.
package southbound

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/fiandev/nanogate/internal/config"
	"github.com/fiandev/nanogate/internal/mcp"
)

const (
	mcpProtocolVersion = "2024-11-05"
	clientName         = "nanogate"
	clientVersion      = "0.1.0"
)

// Client communicates with a single downstream MCP server.
type Client interface {
	Start(ctx context.Context) error
	Call(ctx context.Context, req mcp.Request) (mcp.Response, error)
	CallStream(ctx context.Context, req mcp.Request, emit func(json.RawMessage) error) error
	Notify(ctx context.Context, note mcp.Notification) error
	Close() error
}

// NewClient constructs a southbound Client for the configured server.
func NewClient(cfg config.Server, logger *slog.Logger) (Client, error) {
	return NewClientWithEnv(cfg, logger)
}

// NewClientWithEnv constructs a southbound Client with optional extra
// environment variables ("KEY=VALUE") appended to stdio child processes.
func NewClientWithEnv(cfg config.Server, logger *slog.Logger, extraEnv ...string) (Client, error) {
	if logger == nil {
		logger = slog.Default()
	}
	switch cfg.Protocol {
	case "stdio":
		if cfg.Command == "" {
			return nil, fmt.Errorf("server %s: command required for stdio", cfg.Name)
		}
		return NewStdioClient(cfg, logger, extraEnv...), nil
	case "http":
		if cfg.URL == "" {
			return nil, fmt.Errorf("server %s: url required for http", cfg.Name)
		}
		return NewHTTPClient(cfg, logger), nil
	default:
		return nil, fmt.Errorf("server %s: unsupported protocol %q", cfg.Name, cfg.Protocol)
	}
}

func defaultInitializeParams() (json.RawMessage, error) {
	params := mcp.InitializeParams{
		ProtocolVersion: mcpProtocolVersion,
		Capabilities:    map[string]any{},
		ClientInfo: mcp.Implementation{
			Name:    clientName,
			Version: clientVersion,
		},
	}
	b, err := json.Marshal(params)
	if err != nil {
		return nil, fmt.Errorf("marshal initialize params: %w", err)
	}
	return json.RawMessage(b), nil
}
