// Package gateway wires config, registry, router, transports and optimizer together.
package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"

	"github.com/fiandev/nanogate/internal/child"
	"github.com/fiandev/nanogate/internal/config"
	"github.com/fiandev/nanogate/internal/mcp"
	"github.com/fiandev/nanogate/internal/observability"
	"github.com/fiandev/nanogate/internal/registry"
	"github.com/fiandev/nanogate/internal/router"
	"github.com/fiandev/nanogate/internal/transport/northbound"
	"github.com/fiandev/nanogate/internal/transport/southbound"
)

type runner interface {
	Run(ctx context.Context) error
}

type routerHandler struct {
	router *router.Router
}

func (h routerHandler) Handle(ctx context.Context, req mcp.Request, emit func(json.RawMessage) error) (mcp.Response, error) {
	return h.router.Handle(ctx, req, emit)
}

// ServerStatus describes the probe result for a configured downstream server.
type ServerStatus struct {
	Name      string
	Protocol  string
	Ready     bool
	Tools     int
	Resources int
	Prompts   int
	Err       error
}

// Gateway wires configuration, child lifecycle management, capability registry,
// request router, observability, and the northbound transport server.
type Gateway struct {
	cfg        *config.Config
	logger     *slog.Logger
	metrics    *observability.Metrics
	manager    *child.Manager
	registry   *registry.Registry
	router     *router.Router
	northbound runner
	onReady    func([]ServerStatus)
}

// New constructs a Gateway from cfg and logger.
func New(cfg *config.Config, logger *slog.Logger) (*Gateway, error) {
	return newWithStdio(cfg, logger, os.Stdin, os.Stdout)
}

// NewWithStdio constructs a Gateway using custom stdio streams when northbound_protocol is stdio.
func NewWithStdio(cfg *config.Config, logger *slog.Logger, r io.Reader, w io.Writer) (*Gateway, error) {
	return newWithStdio(cfg, logger, r, w)
}

func newWithStdio(cfg *config.Config, logger *slog.Logger, r io.Reader, w io.Writer) (*Gateway, error) {
	if cfg == nil {
		return nil, errors.New("config must not be nil")
	}
	if logger == nil {
		logger = observability.NewLogger("info")
	}

	metrics := observability.NewMetrics()
	factory := func(srv config.Server) (child.Client, error) {
		return southbound.NewClient(srv, logger)
	}

	mgr, err := child.NewManager(cfg, factory, metrics, logger)
	if err != nil {
		return nil, fmt.Errorf("create child manager: %w", err)
	}

	reg := registry.New()
	rtr := router.New(reg, mgr, metrics)
	handler := routerHandler{router: rtr}

	var nb runner
	switch cfg.Gateway.NorthboundProtocol {
	case "", "stdio":
		nb = northbound.NewStdioServer(r, w, handler, logger)
	case "http":
		nb = northbound.NewHTTPServer(cfg.Gateway.Listen, cfg.Gateway.AuthToken, handler, logger)
	default:
		return nil, fmt.Errorf("unsupported northbound_protocol %q", cfg.Gateway.NorthboundProtocol)
	}

	return &Gateway{
		cfg:        cfg,
		logger:     logger,
		metrics:    metrics,
		manager:    mgr,
		registry:   reg,
		router:     rtr,
		northbound: nb,
	}, nil
}

// Manager returns the underlying child.Manager.
func (g *Gateway) Manager() *child.Manager { return g.manager }

// Registry returns the underlying capability registry.
func (g *Gateway) Registry() *registry.Registry { return g.registry }

// Metrics returns the gateway metrics collector.
func (g *Gateway) Metrics() *observability.Metrics { return g.metrics }

// SetOnReady registers a callback invoked once initial server probing completes.
func (g *Gateway) SetOnReady(fn func([]ServerStatus)) {
	g.onReady = fn
}

// Run probes configured servers, starts the idle reaper, and serves northbound
// traffic until ctx is cancelled or the northbound server exits.
func (g *Gateway) Run(ctx context.Context) error {
	statuses := make([]ServerStatus, len(g.cfg.MCPServers))
	var wg sync.WaitGroup
	for i, srv := range g.cfg.MCPServers {
		wg.Add(1)
		go func(idx int, s config.Server) {
			defer wg.Done()
			st := ServerStatus{
				Name:     s.Name,
				Protocol: s.Protocol,
			}
			caps, err := g.manager.Probe(ctx, s.Name)
			if err != nil {
				g.logger.Warn("child probe failed", "server", s.Name, "error", err)
				st.Err = err
				statuses[idx] = st
				return
			}
			g.registry.SetServer(s.Name, s.NamespacePrefix, caps)
			g.logger.Info("child probed",
				"server", s.Name,
				"tools", len(caps.Tools),
				"resources", len(caps.Resources),
				"prompts", len(caps.Prompts),
			)
			st.Ready = true
			st.Tools = len(caps.Tools)
			st.Resources = len(caps.Resources)
			st.Prompts = len(caps.Prompts)
			statuses[idx] = st
		}(i, srv)
	}
	wg.Wait()

	if ctx.Err() != nil {
		_ = g.manager.Close()
		return nil
	}

	if g.onReady != nil {
		g.onReady(statuses)
	}

	g.manager.Start(ctx)
	runErr := g.northbound.Run(ctx)

	if closeErr := g.manager.Close(); closeErr != nil {
		g.logger.Error("child manager close error", "error", closeErr)
	}

	snap := g.metrics.Snapshot()
	g.logger.Info("gateway stopped",
		"total_requests", snap.TotalRequests,
		"total_errors", snap.TotalErrors,
		"active_children", snap.ActiveChildren,
		"ram_saved_bytes", snap.RAMSavedBytes,
	)

	return runErr
}
