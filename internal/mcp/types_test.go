package mcp

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRPCErrorConstructorsAndErrorString(t *testing.T) {
	tests := []struct {
		name     string
		err      *RPCError
		wantCode int
		wantSub  string
	}{
		{
			name:     "NewRPCError custom",
			err:      NewRPCError(-32000, "custom failure"),
			wantCode: -32000,
			wantSub:  "rpc error -32000: custom failure",
		},
		{
			name:     "NewParseError default",
			err:      NewParseError(""),
			wantCode: ParseError,
			wantSub:  "parse error",
		},
		{
			name:     "NewParseError custom",
			err:      NewParseError("bad json"),
			wantCode: ParseError,
			wantSub:  "bad json",
		},
		{
			name:     "NewInvalidRequest default",
			err:      NewInvalidRequest(""),
			wantCode: InvalidRequest,
			wantSub:  "invalid request",
		},
		{
			name:     "NewMethodNotFound with method",
			err:      NewMethodNotFound("tools/call"),
			wantCode: MethodNotFound,
			wantSub:  "method not found: tools/call",
		},
		{
			name:     "NewMethodNotFound empty",
			err:      NewMethodNotFound(""),
			wantCode: MethodNotFound,
			wantSub:  "method not found",
		},
		{
			name:     "NewInvalidParams default",
			err:      NewInvalidParams(""),
			wantCode: InvalidParams,
			wantSub:  "invalid params",
		},
		{
			name:     "NewInternalError default",
			err:      NewInternalError(""),
			wantCode: InternalError,
			wantSub:  "internal error",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.err.Code != tc.wantCode {
				t.Fatalf("Code = %d, want %d", tc.err.Code, tc.wantCode)
			}
			if !strings.Contains(tc.err.Error(), tc.wantSub) {
				t.Fatalf("Error() = %q, want substring %q", tc.err.Error(), tc.wantSub)
			}
		})
	}

	var nilErr *RPCError
	if got := nilErr.Error(); got != "" {
		t.Fatalf("nil RPCError.Error() = %q, want empty", got)
	}
}

func TestMarshalResult(t *testing.T) {
	tests := []struct {
		name    string
		input   any
		want    string
		wantErr bool
	}{
		{
			name:  "nil value",
			input: nil,
			want:  "null",
		},
		{
			name:  "empty raw message",
			input: json.RawMessage(nil),
			want:  "null",
		},
		{
			name:  "existing raw message",
			input: json.RawMessage(`{"ok":true}`),
			want:  `{"ok":true}`,
		},
		{
			name:  "struct value",
			input: ReadResourceParams{URI: "file:///a.txt"},
			want:  `{"uri":"file:///a.txt"}`,
		},
		{
			name:    "unmarshalable value",
			input:   make(chan int),
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := MarshalResult(tc.input)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if string(got) != tc.want {
				t.Fatalf("MarshalResult = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestNewResponse(t *testing.T) {
	tests := []struct {
		name    string
		id      json.RawMessage
		result  any
		wantErr bool
		wantID  string
	}{
		{
			name:   "numeric id",
			id:     json.RawMessage("1"),
			result: ListToolsResult{Tools: []Tool{}},
			wantID: "1",
		},
		{
			name:   "string id",
			id:     json.RawMessage(`"req-42"`),
			result: map[string]bool{"ok": true},
			wantID: `"req-42"`,
		},
		{
			name:    "empty id",
			id:      nil,
			result:  map[string]bool{"ok": true},
			wantErr: true,
		},
		{
			name:    "unmarshalable result",
			id:      json.RawMessage("2"),
			result:  func() {},
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := NewResponse(tc.id, tc.result)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if resp.JSONRPC != JSONRPCVersion {
				t.Fatalf("JSONRPC = %q, want %q", resp.JSONRPC, JSONRPCVersion)
			}
			if string(resp.ID) != tc.wantID {
				t.Fatalf("ID = %s, want %s", resp.ID, tc.wantID)
			}
			if resp.Error != nil {
				t.Fatalf("expected nil Error, got %+v", resp.Error)
			}
		})
	}
}

func TestNewErrorResponse(t *testing.T) {
	tests := []struct {
		name     string
		id       json.RawMessage
		rpcErr   *RPCError
		wantID   string
		wantCode int
	}{
		{
			name:     "with id and error",
			id:       json.RawMessage("7"),
			rpcErr:   NewMethodNotFound("unknown"),
			wantID:   "7",
			wantCode: MethodNotFound,
		},
		{
			name:     "empty id defaults to null",
			id:       nil,
			rpcErr:   NewParseError("eof"),
			wantID:   "null",
			wantCode: ParseError,
		},
		{
			name:     "nil error defaults to internal error",
			id:       json.RawMessage(`"abc"`),
			rpcErr:   nil,
			wantID:   `"abc"`,
			wantCode: InternalError,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resp := NewErrorResponse(tc.id, tc.rpcErr)
			if resp.JSONRPC != JSONRPCVersion {
				t.Fatalf("JSONRPC = %q, want %q", resp.JSONRPC, JSONRPCVersion)
			}
			if string(resp.ID) != tc.wantID {
				t.Fatalf("ID = %s, want %s", resp.ID, tc.wantID)
			}
			if resp.Error == nil || resp.Error.Code != tc.wantCode {
				t.Fatalf("Error = %+v, want code %d", resp.Error, tc.wantCode)
			}
			if len(resp.Result) != 0 {
				t.Fatalf("expected empty Result, got %s", resp.Result)
			}
		})
	}
}

func TestIsNotification(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		req  *Request
		want bool
	}{
		{
			name: "nil request",
			req:  nil,
			want: false,
		},
		{
			name: "notification without id",
			raw:  `{"jsonrpc":"2.0","method":"notifications/initialized"}`,
			want: true,
		},
		{
			name: "request with numeric id",
			raw:  `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`,
			want: false,
		},
		{
			name: "request with string id",
			raw:  `{"jsonrpc":"2.0","id":"1","method":"tools/list"}`,
			want: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := tc.req
			if tc.raw != "" {
				req = &Request{}
				if err := json.Unmarshal([]byte(tc.raw), req); err != nil {
					t.Fatalf("unmarshal: %v", err)
				}
			}
			if got := IsNotification(req); got != tc.want {
				t.Fatalf("IsNotification = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestMCPTypesRoundTrip(t *testing.T) {
	tests := []struct {
		name string
		val  any
		new  func() any
	}{
		{
			name: "InitializeParams",
			val: &InitializeParams{
				ProtocolVersion: "2024-11-05",
				Capabilities:    map[string]any{"roots": map[string]any{"listChanged": true}},
				ClientInfo:      Implementation{Name: "claude", Version: "1.0.0"},
			},
			new: func() any { return &InitializeParams{} },
		},
		{
			name: "InitializeResult",
			val: &InitializeResult{
				ProtocolVersion: "2024-11-05",
				Capabilities: ServerCapabilities{
					Tools:     &ToolsCapability{ListChanged: true},
					Resources: &ResourcesCapability{Subscribe: true, ListChanged: true},
					Prompts:   &PromptsCapability{ListChanged: false},
				},
				ServerInfo:   Implementation{Name: "nanogate", Version: "0.1.0"},
				Instructions: "gateway ready",
			},
			new: func() any { return &InitializeResult{} },
		},
		{
			name: "ListToolsResult",
			val: &ListToolsResult{
				Tools: []Tool{
					{
						Name:        "github__create_issue",
						Description: "Create an issue",
						InputSchema: json.RawMessage(`{"type":"object","properties":{"title":{"type":"string"}}}`),
					},
				},
				NextCursor: "cursor-2",
			},
			new: func() any { return &ListToolsResult{} },
		},
		{
			name: "CallToolParams",
			val: &CallToolParams{
				Name:      "echo",
				Arguments: json.RawMessage(`{"text":"hello"}`),
			},
			new: func() any { return &CallToolParams{} },
		},
		{
			name: "CallToolResult",
			val: &CallToolResult{
				Content: []Content{{Type: "text", Text: "hello"}},
				IsError: false,
			},
			new: func() any { return &CallToolResult{} },
		},
		{
			name: "ListResourcesResult",
			val: &ListResourcesResult{
				Resources: []Resource{
					{URI: "file:///readme.md", Name: "README", MimeType: "text/markdown"},
				},
			},
			new: func() any { return &ListResourcesResult{} },
		},
		{
			name: "ReadResourceResult",
			val: &ReadResourceResult{
				Contents: []ResourceContents{
					{URI: "file:///readme.md", MimeType: "text/markdown", Text: "# Hello"},
				},
			},
			new: func() any { return &ReadResourceResult{} },
		},
		{
			name: "ListPromptsResult",
			val: &ListPromptsResult{
				Prompts: []Prompt{
					{
						Name:        "summarize",
						Description: "Summarize text",
						Arguments:   []PromptArgument{{Name: "text", Required: true}},
					},
				},
			},
			new: func() any { return &ListPromptsResult{} },
		},
		{
			name: "GetPromptParams",
			val: &GetPromptParams{
				Name:      "summarize",
				Arguments: map[string]string{"text": "abc"},
			},
			new: func() any { return &GetPromptParams{} },
		},
		{
			name: "GetPromptResult",
			val: &GetPromptResult{
				Description: "Summary prompt",
				Messages: []PromptMessage{
					{Role: "user", Content: Content{Type: "text", Text: "Summarize: abc"}},
				},
			},
			new: func() any { return &GetPromptResult{} },
		},
		{
			name: "Capabilities",
			val: &Capabilities{
				Tools:     []Tool{{Name: "t1", InputSchema: json.RawMessage(`{"type":"object"}`)}},
				Resources: []Resource{{URI: "mem://1", Name: "r1"}},
				Prompts:   []Prompt{{Name: "p1"}},
			},
			new: func() any { return &Capabilities{} },
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			b, err := json.Marshal(tc.val)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			dst := tc.new()
			if err := json.Unmarshal(b, dst); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			b2, err := json.Marshal(dst)
			if err != nil {
				t.Fatalf("remarshal: %v", err)
			}
			if string(b) != string(b2) {
				t.Fatalf("round-trip mismatch:\n got: %s\nwant: %s", b2, b)
			}
		})
	}
}

func TestInitializeParamsCapabilitiesObject(t *testing.T) {
	for _, tc := range []struct {
		name string
		caps map[string]any
	}{
		{name: "empty", caps: map[string]any{}},
		{name: "nil", caps: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, err := json.Marshal(InitializeParams{
				ProtocolVersion: "2024-11-05",
				Capabilities:    tc.caps,
				ClientInfo:      Implementation{Name: "nanogate", Version: "0.1.0"},
			})
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}

			var obj map[string]json.RawMessage
			if err := json.Unmarshal(b, &obj); err != nil {
				t.Fatalf("unmarshal object: %v", err)
			}
			raw, ok := obj["capabilities"]
			if !ok {
				t.Fatalf("capabilities key missing in %s", b)
			}
			if string(raw) != "{}" {
				t.Fatalf("capabilities = %s, want {}", raw)
			}
		})
	}
}
