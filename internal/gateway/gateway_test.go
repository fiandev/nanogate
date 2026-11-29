package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"testing"

	"github.com/fiandev/nanogate/internal/child"
	"github.com/fiandev/nanogate/internal/config"
	"github.com/fiandev/nanogate/internal/mcp"
	"github.com/fiandev/nanogate/internal/observability"
	"github.com/fiandev/nanogate/internal/registry"
	"github.com/fiandev/nanogate/internal/router"
)

type fakeClient struct {
	startErr error
}

func (f *fakeClient) Start(context.Context) error { return f.startErr }

func (f *fakeClient) Call(_ context.Context, req mcp.Request) (mcp.Response, error) {
	var result any
	switch req.Method {
	case "tools/list":
		result = mcp.ListToolsResult{Tools: []mcp.Tool{{Name: "t1"}, {Name: "t2"}}}
	case "resources/list":
		result = mcp.ListResourcesResult{Resources: []mcp.Resource{{URI: "file:///a", Name: "a"}}}
	case "prompts/list":
		result = mcp.ListPromptsResult{}
	default:
		result = map[string]any{}
	}
	raw, _ := json.Marshal(result)
	return mcp.Response{JSONRPC: mcp.JSONRPCVersion, ID: req.ID, Result: raw}, nil
}

func (f *fakeClient) CallStream(context.Context, mcp.Request, func(json.RawMessage) error) error {
	return nil
}

func (f *fakeClient) Notify(context.Context, mcp.Notification) error { return nil }
func (f *fakeClient) Close() error                                   { return nil }

type fakeRunner struct {
	onRun func()
}

func (r *fakeRunner) Run(context.Context) error {
	if r.onRun != nil {
		r.onRun()
	}
	return nil
}

func TestSetOnReady(t *testing.T) {
	cfg := &config.Config{
		Gateway: config.Gateway{
			NorthboundProtocol: "stdio",
			Optimization:       config.Optimization{IdleTimeoutSeconds: 60},
		},
		MCPServers: []config.Server{
			{Name: "alpha", Protocol: "stdio"},
			{Name: "beta", Protocol: "http", URL: "http://localhost:9999"},
		},
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	metrics := observability.NewMetrics()
	probeErr := errors.New("dial failed")

	mgr, err := child.NewManager(cfg, func(s config.Server) (child.Client, error) {
		if s.Name == "beta" {
			return &fakeClient{startErr: probeErr}, nil
		}
		return &fakeClient{}, nil
	}, metrics, logger)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	reg := registry.New()
	var events []string
	var got []ServerStatus

	gw := &Gateway{
		cfg:      cfg,
		logger:   logger,
		metrics:  metrics,
		manager:  mgr,
		registry: reg,
		router:   router.New(reg, mgr, metrics),
		northbound: &fakeRunner{
			onRun: func() { events = append(events, "northbound") },
		},
	}
	gw.SetOnReady(func(statuses []ServerStatus) {
		events = append(events, "ready")
		got = statuses
	})

	if err := gw.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if len(events) != 2 || events[0] != "ready" || events[1] != "northbound" {
		t.Fatalf("unexpected event order: %v", events)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 statuses, got %d", len(got))
	}
	if got[0].Name != "alpha" || got[0].Protocol != "stdio" || !got[0].Ready || got[0].Tools != 2 || got[0].Resources != 1 || got[0].Prompts != 0 || got[0].Err != nil {
		t.Fatalf("unexpected status[0]: %+v", got[0])
	}
	if got[1].Name != "beta" || got[1].Protocol != "http" || got[1].Ready || !errors.Is(got[1].Err, probeErr) {
		t.Fatalf("unexpected status[1]: %+v", got[1])
	}
}
