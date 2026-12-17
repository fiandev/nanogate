package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
)

// JSONRPCVersion is the supported JSON-RPC protocol version.
const JSONRPCVersion = "2.0"

// Standard JSON-RPC 2.0 error codes.
const (
	ParseError     = -32700
	InvalidRequest = -32600
	MethodNotFound = -32601
	InvalidParams  = -32602
	InternalError  = -32603
)

// Request represents a JSON-RPC 2.0 request or notification.
type Request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// Response represents a JSON-RPC 2.0 response.
type Response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// Notification represents a JSON-RPC 2.0 notification (no ID).
type Notification struct {
	JSONRPC string          `json:"jsonrpc"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// RPCError represents a JSON-RPC 2.0 error object.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// Error implements the error interface.
func (e *RPCError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("rpc error %d: %s", e.Code, e.Message)
}

// NewRPCError constructs an RPCError with the given code and message.
func NewRPCError(code int, message string) *RPCError {
	return &RPCError{Code: code, Message: message}
}

// NewParseError constructs a JSON-RPC parse error (-32700).
func NewParseError(message string) *RPCError {
	if message == "" {
		message = "parse error"
	}
	return &RPCError{Code: ParseError, Message: message}
}

// NewInvalidRequest constructs a JSON-RPC invalid request error (-32600).
func NewInvalidRequest(message string) *RPCError {
	if message == "" {
		message = "invalid request"
	}
	return &RPCError{Code: InvalidRequest, Message: message}
}

// NewMethodNotFound constructs a JSON-RPC method not found error (-32601).
func NewMethodNotFound(method string) *RPCError {
	msg := "method not found"
	if method != "" {
		msg = fmt.Sprintf("method not found: %s", method)
	}
	return &RPCError{Code: MethodNotFound, Message: msg}
}

// NewInvalidParams constructs a JSON-RPC invalid params error (-32602).
func NewInvalidParams(message string) *RPCError {
	if message == "" {
		message = "invalid params"
	}
	return &RPCError{Code: InvalidParams, Message: message}
}

// NewInternalError constructs a JSON-RPC internal error (-32603).
func NewInternalError(message string) *RPCError {
	if message == "" {
		message = "internal error"
	}
	return &RPCError{Code: InternalError, Message: message}
}

// MarshalResult encodes v as json.RawMessage. If v is already a json.RawMessage,
// it is returned directly; if v is nil, JSON null is returned.
func MarshalResult(v any) (json.RawMessage, error) {
	if v == nil {
		return json.RawMessage("null"), nil
	}
	if raw, ok := v.(json.RawMessage); ok {
		if len(raw) == 0 {
			return json.RawMessage("null"), nil
		}
		return raw, nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("marshal result: %w", err)
	}
	return json.RawMessage(b), nil
}

// NewResponse builds a successful JSON-RPC 2.0 response for id and result.
func NewResponse(id json.RawMessage, result any) (*Response, error) {
	if len(id) == 0 {
		return nil, errors.New("response id must not be empty")
	}
	raw, err := MarshalResult(result)
	if err != nil {
		return nil, err
	}
	return &Response{
		JSONRPC: JSONRPCVersion,
		ID:      id,
		Result:  raw,
	}, nil
}

// NewErrorResponse builds a JSON-RPC 2.0 error response.
// If id is empty, it defaults to JSON null per JSON-RPC 2.0.
func NewErrorResponse(id json.RawMessage, rpcErr *RPCError) *Response {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	if rpcErr == nil {
		rpcErr = NewInternalError("")
	}
	return &Response{
		JSONRPC: JSONRPCVersion,
		ID:      id,
		Error:   rpcErr,
	}
}

// IsNotification reports whether req is a JSON-RPC 2.0 notification (no ID).
func IsNotification(req *Request) bool {
	return req != nil && len(req.ID) == 0
}

// Implementation identifies an MCP client or server implementation.
type Implementation struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// ToolsCapability describes server tool capabilities.
type ToolsCapability struct {
	ListChanged bool `json:"listChanged,omitempty"`
}

// ResourcesCapability describes server resource capabilities.
type ResourcesCapability struct {
	Subscribe   bool `json:"subscribe,omitempty"`
	ListChanged bool `json:"listChanged,omitempty"`
}

// PromptsCapability describes server prompt capabilities.
type PromptsCapability struct {
	ListChanged bool `json:"listChanged,omitempty"`
}

// ServerCapabilities describes capabilities supported by an MCP server.
type ServerCapabilities struct {
	Tools        *ToolsCapability     `json:"tools,omitempty"`
	Resources    *ResourcesCapability `json:"resources,omitempty"`
	Prompts      *PromptsCapability   `json:"prompts,omitempty"`
	Logging      map[string]any       `json:"logging,omitempty"`
	Experimental map[string]any       `json:"experimental,omitempty"`
}

// InitializeParams is sent by the client in the initialize request.
type InitializeParams struct {
	ProtocolVersion string         `json:"protocolVersion"`
	Capabilities    map[string]any `json:"capabilities"`
	ClientInfo      Implementation `json:"clientInfo"`
}

// MarshalJSON ensures Capabilities never serializes as null when nil.
func (p InitializeParams) MarshalJSON() ([]byte, error) {
	type alias InitializeParams
	a := alias(p)
	if a.Capabilities == nil {
		a.Capabilities = map[string]any{}
	}
	return json.Marshal(a)
}

// InitializeResult is returned by the server in response to initialize.
type InitializeResult struct {
	ProtocolVersion string             `json:"protocolVersion"`
	Capabilities    ServerCapabilities `json:"capabilities"`
	ServerInfo      Implementation     `json:"serverInfo"`
	Instructions    string             `json:"instructions,omitempty"`
}

// Tool describes an MCP tool exposed by a server.
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

// ListToolsResult is the response payload for tools/list.
type ListToolsResult struct {
	Tools      []Tool `json:"tools"`
	NextCursor string `json:"nextCursor,omitempty"`
}

// CallToolParams is the request payload for tools/call.
type CallToolParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
}

// Content represents a piece of content in tool or prompt results.
type Content struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
}

// CallToolResult is the response payload for tools/call.
type CallToolResult struct {
	Content []Content `json:"content"`
	IsError bool      `json:"isError,omitempty"`
}

// Resource describes an MCP resource exposed by a server.
type Resource struct {
	URI         string `json:"uri"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	MimeType    string `json:"mimeType,omitempty"`
}

// ListResourcesResult is the response payload for resources/list.
type ListResourcesResult struct {
	Resources  []Resource `json:"resources"`
	NextCursor string     `json:"nextCursor,omitempty"`
}

// ReadResourceParams is the request payload for resources/read.
type ReadResourceParams struct {
	URI string `json:"uri"`
}

// ResourceContents holds the contents of a read resource.
type ResourceContents struct {
	URI      string `json:"uri"`
	MimeType string `json:"mimeType,omitempty"`
	Text     string `json:"text,omitempty"`
	Blob     string `json:"blob,omitempty"`
}

// ReadResourceResult is the response payload for resources/read.
type ReadResourceResult struct {
	Contents []ResourceContents `json:"contents"`
}

// PromptArgument describes an argument accepted by a prompt.
type PromptArgument struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required,omitempty"`
}

// Prompt describes an MCP prompt template.
type Prompt struct {
	Name        string           `json:"name"`
	Description string           `json:"description,omitempty"`
	Arguments   []PromptArgument `json:"arguments,omitempty"`
}

// ListPromptsResult is the response payload for prompts/list.
type ListPromptsResult struct {
	Prompts    []Prompt `json:"prompts"`
	NextCursor string   `json:"nextCursor,omitempty"`
}

// GetPromptParams is the request payload for prompts/get.
type GetPromptParams struct {
	Name      string            `json:"name"`
	Arguments map[string]string `json:"arguments,omitempty"`
}

// PromptMessage represents a message returned from prompts/get.
type PromptMessage struct {
	Role    string  `json:"role"`
	Content Content `json:"content"`
}

// GetPromptResult is the response payload for prompts/get.
type GetPromptResult struct {
	Description string          `json:"description,omitempty"`
	Messages    []PromptMessage `json:"messages"`
}

// Capabilities aggregates a server's cached tools, resources, and prompts.
type Capabilities struct {
	Tools     []Tool     `json:"tools,omitempty"`
	Resources []Resource `json:"resources,omitempty"`
	Prompts   []Prompt   `json:"prompts,omitempty"`
}

// ElicitationCreateParams is sent from server to client for "elicitation/create".
type ElicitationCreateParams struct {
	Message         string         `json:"message"`
	RequestedSchema map[string]any `json:"requestedSchema"`
}

// ElicitationCreateResult is the client's response to "elicitation/create".
type ElicitationCreateResult struct {
	Action  string         `json:"action"` // "accept" | "decline" | "cancel"
	Content map[string]any `json:"content,omitempty"`
}

// ClientSupportsElicitation inspects initialize params to check whether the
// client advertised the "elicitation" capability.
func ClientSupportsElicitation(rawParams json.RawMessage) bool {
	if len(rawParams) == 0 {
		return false
	}
	var p InitializeParams
	if err := json.Unmarshal(rawParams, &p); err != nil {
		return false
	}
	_, ok := p.Capabilities["elicitation"]
	return ok
}
