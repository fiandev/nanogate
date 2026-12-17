// Package router maps namespaced calls to child servers, strips namespaces and
package router

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime/debug"
	"time"

	"github.com/fiandev/nanogate/internal/mcp"
	"github.com/fiandev/nanogate/internal/observability"
	"github.com/fiandev/nanogate/internal/registry"
)

func resolveServerVersion() string {
	if info, ok := debug.ReadBuildInfo(); ok {
		return info.Main.Version
	}
	return ""
}

// Invoker dispatches MCP requests to a named child server.
type Invoker interface {
	Call(ctx context.Context, server string, req mcp.Request) (mcp.Response, error)
	CallStream(ctx context.Context, server string, req mcp.Request, emit func(json.RawMessage) error) error
}

// TokenSaver optionally compacts tool call results before returning them to
// the northbound client.
type TokenSaver interface {
	CompactResult(ctx context.Context, toolName string, result json.RawMessage) json.RawMessage
}

// Router handles MCP JSON-RPC requests using cached capabilities and an Invoker.
type Router struct {
	registry   *registry.Registry
	invoker    Invoker
	metrics    *observability.Metrics
	tokenSaver TokenSaver
	version    string
}

// SetTokenSaver attaches an optional TokenSaver to compact tools/call results.
func (r *Router) SetTokenSaver(ts TokenSaver) {
	r.tokenSaver = ts
}

// New creates a Router wired to reg, invoker, and optional metrics.
func New(reg *registry.Registry, invoker Invoker, metrics *observability.Metrics) *Router {
	if reg == nil {
		reg = registry.New()
	}
	return &Router{
		registry: reg,
		invoker:  invoker,
		metrics:  metrics,
		version:  resolveServerVersion(),
	}
}

// Handle routes an incoming MCP request, handling lifecycle and list calls locally
// and forwarding execution calls to the owning child server.
func (r *Router) Handle(ctx context.Context, req mcp.Request, emit func(json.RawMessage) error) (mcp.Response, error) {
	switch req.Method {
	case "initialize":
		if len(req.Params) == 0 {
			return *mcp.NewErrorResponse(req.ID, mcp.NewInvalidParams("missing protocolVersion")), nil
		}
		var params mcp.InitializeParams
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return *mcp.NewErrorResponse(req.ID, mcp.NewInvalidParams("invalid params JSON")), nil
		}
		if params.ProtocolVersion == "" {
			return *mcp.NewErrorResponse(req.ID, mcp.NewInvalidParams("missing protocolVersion")), nil
		}
		version := r.version
		if version == "" {
			version = resolveServerVersion()
		}
		return r.respond(req.ID, mcp.InitializeResult{
			ProtocolVersion: params.ProtocolVersion,
			Capabilities: mcp.ServerCapabilities{
				Tools:     &mcp.ToolsCapability{ListChanged: true},
				Resources: &mcp.ResourcesCapability{ListChanged: true},
				Prompts:   &mcp.PromptsCapability{ListChanged: true},
			},
			ServerInfo: mcp.Implementation{
				Name:    "nanogate",
				Version: version,
			},
		})
	case "notifications/initialized":
		return mcp.Response{
			JSONRPC: mcp.JSONRPCVersion,
			ID:      req.ID,
		}, nil
	case "ping":
		return r.respond(req.ID, json.RawMessage("{}"))
	case "tools/list":
		return r.respond(req.ID, mcp.ListToolsResult{
			Tools: r.registry.ListTools(),
		})
	case "resources/list":
		return r.respond(req.ID, mcp.ListResourcesResult{
			Resources: r.registry.ListResources(),
		})
	case "prompts/list":
		return r.respond(req.ID, mcp.ListPromptsResult{
			Prompts: r.registry.ListPrompts(),
		})
	case "tools/call":
		return r.forwardCall(ctx, req, "name", r.registry.ResolveTool, emit)
	case "resources/read":
		return r.forwardCall(ctx, req, "uri", r.registry.ResolveResource, emit)
	case "prompts/get":
		return r.forwardCall(ctx, req, "name", r.registry.ResolvePrompt, emit)
	default:
		return *mcp.NewErrorResponse(req.ID, mcp.NewMethodNotFound(req.Method)), nil
	}
}

func (r *Router) respond(id json.RawMessage, result any) (mcp.Response, error) {
	resp, err := mcp.NewResponse(id, result)
	if err != nil {
		return *mcp.NewErrorResponse(id, mcp.NewInternalError(err.Error())), nil
	}
	return *resp, nil
}

func (r *Router) forwardCall(
	ctx context.Context,
	req mcp.Request,
	field string,
	resolve func(string) (string, string, bool),
	emit func(json.RawMessage) error,
) (mcp.Response, error) {
	if len(req.Params) == 0 {
		return *mcp.NewErrorResponse(req.ID, mcp.NewInvalidParams("missing params")), nil
	}

	var params map[string]json.RawMessage
	if err := json.Unmarshal(req.Params, &params); err != nil {
		return *mcp.NewErrorResponse(req.ID, mcp.NewInvalidParams("invalid params JSON")), nil
	}

	rawVal, ok := params[field]
	if !ok {
		return *mcp.NewErrorResponse(req.ID, mcp.NewInvalidParams(fmt.Sprintf("missing %s", field))), nil
	}

	var exposed string
	if err := json.Unmarshal(rawVal, &exposed); err != nil || exposed == "" {
		return *mcp.NewErrorResponse(req.ID, mcp.NewInvalidParams(fmt.Sprintf("invalid %s", field))), nil
	}

	server, original, found := resolve(exposed)
	if !found {
		return *mcp.NewErrorResponse(req.ID, mcp.NewInvalidParams(fmt.Sprintf("unknown %s: %s", field, exposed))), nil
	}

	rewrittenVal, err := json.Marshal(original)
	if err != nil {
		return *mcp.NewErrorResponse(req.ID, mcp.NewInternalError(err.Error())), nil
	}
	params[field] = rewrittenVal

	rewrittenParams, err := json.Marshal(params)
	if err != nil {
		return *mcp.NewErrorResponse(req.ID, mcp.NewInternalError(err.Error())), nil
	}

	fwdReq := req
	fwdReq.Params = rewrittenParams

	if r.invoker == nil {
		return *mcp.NewErrorResponse(req.ID, mcp.NewInternalError("invoker not configured")), nil
	}

	start := time.Now()
	if emit != nil {
		err := r.invoker.CallStream(ctx, server, fwdReq, emit)
		r.record(server, start, err)
		if err != nil {
			return *mcp.NewErrorResponse(req.ID, mcp.NewInternalError(err.Error())), err
		}
		return mcp.Response{
			JSONRPC: mcp.JSONRPCVersion,
			ID:      req.ID,
			Result:  json.RawMessage("{}"),
		}, nil
	}

	resp, err := r.invoker.Call(ctx, server, fwdReq)
	recErr := err
	if recErr == nil && resp.Error != nil {
		recErr = resp.Error
	}
	r.record(server, start, recErr)
	if err != nil {
		return *mcp.NewErrorResponse(req.ID, mcp.NewInternalError(err.Error())), err
	}
	if resp.JSONRPC == "" {
		resp.JSONRPC = mcp.JSONRPCVersion
	}
	if len(resp.ID) == 0 {
		resp.ID = req.ID
	}
	if r.tokenSaver != nil && req.Method == "tools/call" && resp.Error == nil {
		resp.Result = r.tokenSaver.CompactResult(ctx, original, resp.Result)
	}
	return resp, nil
}

func (r *Router) record(server string, start time.Time, err error) {
	if r.metrics != nil {
		r.metrics.RecordRequest(server, time.Since(start), err)
	}
}
