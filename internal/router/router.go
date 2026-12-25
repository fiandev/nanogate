// Package router maps namespaced calls to child servers, strips namespaces and
package router

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fiandev/nanogate/internal/mcp"
	"github.com/fiandev/nanogate/internal/observability"
	"github.com/fiandev/nanogate/internal/registry"
	"github.com/fiandev/nanogate/internal/security"
	"github.com/fiandev/nanogate/internal/transport/northbound"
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

// ToolHandler defines a built-in tool served directly by the gateway without
// forwarding to any child server.
type ToolHandler struct {
	Tool mcp.Tool
	Call func(ctx context.Context, args json.RawMessage) (mcp.CallToolResult, error)
}

// ResourceHandler defines a built-in resource served directly by the gateway.
type ResourceHandler struct {
	Resource mcp.Resource
	Read     func(ctx context.Context) (mcp.ReadResourceResult, error)
}

// PromptHandler defines a built-in prompt served directly by the gateway.
type PromptHandler struct {
	Prompt mcp.Prompt
	Get    func(ctx context.Context, args map[string]string) (mcp.GetPromptResult, error)
}

// Router handles MCP JSON-RPC requests using cached capabilities and an Invoker.
type Router struct {
	registry   *registry.Registry
	invoker    Invoker
	metrics    *observability.Metrics
	tokenSaver TokenSaver
	security   *security.Engine
	version    string

	builtinMu        sync.RWMutex
	instructions     string
	builtinTools     map[string]ToolHandler
	builtinResources map[string]ResourceHandler
	builtinPrompts   map[string]PromptHandler
}

// SetTokenSaver attaches an optional TokenSaver to compact tools/call results.
func (r *Router) SetTokenSaver(ts TokenSaver) {
	r.tokenSaver = ts
}

// SetSecurity attaches a path-based security Engine to enforce tool/resource permissions.
func (r *Router) SetSecurity(sec *security.Engine) {
	r.security = sec
}

// SetInstructions sets the instructions string returned in InitializeResult.
func (r *Router) SetInstructions(instructions string) {
	r.builtinMu.Lock()
	r.instructions = instructions
	r.builtinMu.Unlock()
}

// RegisterBuiltinTool registers a gateway-local tool that survives registry reloads.
func (r *Router) RegisterBuiltinTool(h ToolHandler) {
	if h.Tool.Name == "" || h.Call == nil {
		return
	}
	r.builtinMu.Lock()
	if r.builtinTools == nil {
		r.builtinTools = make(map[string]ToolHandler)
	}
	r.builtinTools[h.Tool.Name] = h
	r.builtinMu.Unlock()
}

// RegisterBuiltinResource registers a gateway-local resource that survives registry reloads.
func (r *Router) RegisterBuiltinResource(h ResourceHandler) {
	if h.Resource.URI == "" || h.Read == nil {
		return
	}
	r.builtinMu.Lock()
	if r.builtinResources == nil {
		r.builtinResources = make(map[string]ResourceHandler)
	}
	r.builtinResources[h.Resource.URI] = h
	r.builtinMu.Unlock()
}

// RegisterBuiltinPrompt registers a gateway-local prompt that survives registry reloads.
func (r *Router) RegisterBuiltinPrompt(h PromptHandler) {
	if h.Prompt.Name == "" || h.Get == nil {
		return
	}
	r.builtinMu.Lock()
	if r.builtinPrompts == nil {
		r.builtinPrompts = make(map[string]PromptHandler)
	}
	r.builtinPrompts[h.Prompt.Name] = h
	r.builtinMu.Unlock()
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
		r.builtinMu.RLock()
		instructions := r.instructions
		r.builtinMu.RUnlock()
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
			Instructions: instructions,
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
			Tools: r.listTools(),
		})
	case "resources/list":
		return r.respond(req.ID, mcp.ListResourcesResult{
			Resources: r.listResources(),
		})
	case "prompts/list":
		return r.respond(req.ID, mcp.ListPromptsResult{
			Prompts: r.listPrompts(),
		})
	case "tools/call":
		if resp, handled := r.callBuiltinTool(ctx, req); handled {
			return resp, nil
		}
		return r.forwardCall(ctx, req, "name", r.registry.ResolveTool, emit)
	case "resources/read":
		if resp, handled := r.readBuiltinResource(ctx, req); handled {
			return resp, nil
		}
		return r.forwardCall(ctx, req, "uri", r.registry.ResolveResource, emit)
	case "prompts/get":
		if resp, handled := r.getBuiltinPrompt(ctx, req); handled {
			return resp, nil
		}
		return r.forwardCall(ctx, req, "name", r.registry.ResolvePrompt, emit)
	default:
		return *mcp.NewErrorResponse(req.ID, mcp.NewMethodNotFound(req.Method)), nil
	}
}

func (r *Router) listTools() []mcp.Tool {
	tools := r.registry.ListTools()
	r.builtinMu.RLock()
	if len(r.builtinTools) == 0 {
		r.builtinMu.RUnlock()
		return tools
	}
	builtins := make([]mcp.Tool, 0, len(r.builtinTools))
	for _, h := range r.builtinTools {
		builtins = append(builtins, h.Tool)
	}
	r.builtinMu.RUnlock()
	slices.SortFunc(builtins, func(a, b mcp.Tool) int { return strings.Compare(a.Name, b.Name) })
	return append(builtins, tools...)
}

func (r *Router) listResources() []mcp.Resource {
	resources := r.registry.ListResources()
	r.builtinMu.RLock()
	if len(r.builtinResources) == 0 {
		r.builtinMu.RUnlock()
		return resources
	}
	builtins := make([]mcp.Resource, 0, len(r.builtinResources))
	for _, h := range r.builtinResources {
		builtins = append(builtins, h.Resource)
	}
	r.builtinMu.RUnlock()
	slices.SortFunc(builtins, func(a, b mcp.Resource) int { return strings.Compare(a.URI, b.URI) })
	return append(builtins, resources...)
}

func (r *Router) listPrompts() []mcp.Prompt {
	prompts := r.registry.ListPrompts()
	r.builtinMu.RLock()
	if len(r.builtinPrompts) == 0 {
		r.builtinMu.RUnlock()
		return prompts
	}
	builtins := make([]mcp.Prompt, 0, len(r.builtinPrompts))
	for _, h := range r.builtinPrompts {
		builtins = append(builtins, h.Prompt)
	}
	r.builtinMu.RUnlock()
	slices.SortFunc(builtins, func(a, b mcp.Prompt) int { return strings.Compare(a.Name, b.Name) })
	return append(builtins, prompts...)
}

func (r *Router) callBuiltinTool(ctx context.Context, req mcp.Request) (mcp.Response, bool) {
	if len(req.Params) == 0 {
		return mcp.Response{}, false
	}
	var params mcp.CallToolParams
	if err := json.Unmarshal(req.Params, &params); err != nil || params.Name == "" {
		return mcp.Response{}, false
	}
	r.builtinMu.RLock()
	h, ok := r.builtinTools[params.Name]
	r.builtinMu.RUnlock()
	if !ok {
		return mcp.Response{}, false
	}
	res, err := h.Call(ctx, params.Arguments)
	if err != nil {
		resp, _ := r.respond(req.ID, mcp.CallToolResult{
			IsError: true,
			Content: []mcp.Content{{Type: "text", Text: err.Error()}},
		})
		return resp, true
	}
	resp, _ := r.respond(req.ID, res)
	return resp, true
}

func (r *Router) readBuiltinResource(ctx context.Context, req mcp.Request) (mcp.Response, bool) {
	if len(req.Params) == 0 {
		return mcp.Response{}, false
	}
	var params mcp.ReadResourceParams
	if err := json.Unmarshal(req.Params, &params); err != nil || params.URI == "" {
		return mcp.Response{}, false
	}
	r.builtinMu.RLock()
	h, ok := r.builtinResources[params.URI]
	r.builtinMu.RUnlock()
	if !ok {
		return mcp.Response{}, false
	}
	res, err := h.Read(ctx)
	if err != nil {
		return *mcp.NewErrorResponse(req.ID, mcp.NewInternalError(err.Error())), true
	}
	resp, _ := r.respond(req.ID, res)
	return resp, true
}

func (r *Router) getBuiltinPrompt(ctx context.Context, req mcp.Request) (mcp.Response, bool) {
	if len(req.Params) == 0 {
		return mcp.Response{}, false
	}
	var params mcp.GetPromptParams
	if err := json.Unmarshal(req.Params, &params); err != nil || params.Name == "" {
		return mcp.Response{}, false
	}
	r.builtinMu.RLock()
	h, ok := r.builtinPrompts[params.Name]
	r.builtinMu.RUnlock()
	if !ok {
		return mcp.Response{}, false
	}
	res, err := h.Get(ctx, params.Arguments)
	if err != nil {
		return *mcp.NewErrorResponse(req.ID, mcp.NewInternalError(err.Error())), true
	}
	resp, _ := r.respond(req.ID, res)
	return resp, true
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

	if r.security != nil && (req.Method == "tools/call" || req.Method == "resources/read") {
		if err := r.checkSecurity(ctx, req.Method, server, original, rewrittenParams); err != nil {
			r.record(server, time.Now(), err)
			if req.Method == "tools/call" {
				return r.respond(req.ID, mcp.CallToolResult{
					IsError: true,
					Content: []mcp.Content{{Type: "text", Text: err.Error()}},
				})
			}
			return *mcp.NewErrorResponse(req.ID, mcp.NewRPCError(-32001, err.Error())), nil
		}
	}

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

func (r *Router) checkSecurity(ctx context.Context, method, server, target string, params json.RawMessage) error {
	var (
		sessionID = "default"
		asker     security.Asker
	)
	if el := northbound.ElicitorFromContext(ctx); el != nil {
		if id := el.SessionID(); id != "" {
			sessionID = id
		}
		if el.SupportsElicitation() {
			asker = elicitorAsker{el: el}
		}
	}
	return r.security.Check(ctx, sessionID, server, target, params, asker)
}

type elicitorAsker struct {
	el northbound.Elicitor
}

func (a elicitorAsker) Ask(ctx context.Context, req security.AskRequest) (bool, error) {
	mode := "this call"
	if req.Permit == security.PermitAsk {
		mode = "this session"
	}
	msg := fmt.Sprintf("Security confirmation (%s) for %s.%s accessing %v. Allow for %s?",
		req.Permit, req.Server, req.Tool, req.Paths, mode)
	res, err := a.el.Elicit(ctx, mcp.ElicitationCreateParams{
		Message: msg,
		RequestedSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"confirm": map[string]any{
					"type":        "boolean",
					"title":       "Allow access",
					"description": fmt.Sprintf("Allow %s.%s to access %v", req.Server, req.Tool, req.Paths),
					"default":     false,
				},
			},
			"required": []string{"confirm"},
		},
	})
	if err != nil {
		return false, err
	}
	if res.Action != "accept" {
		return false, nil
	}
	if len(res.Content) == 0 {
		return true, nil
	}
	if v, ok := res.Content["confirm"].(bool); ok {
		return v, nil
	}
	return true, nil
}
