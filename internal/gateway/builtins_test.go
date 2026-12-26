package gateway

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fiandev/nanogate/internal/config"
	"github.com/fiandev/nanogate/internal/mcp"
	"github.com/fiandev/nanogate/internal/registry"
	"github.com/fiandev/nanogate/internal/transport/northbound"
)

type stubElicitor struct {
	supports bool
	result   mcp.ElicitationCreateResult
	err      error
	called   bool
}

func (e *stubElicitor) SessionID() string         { return "test-session" }
func (e *stubElicitor) SupportsElicitation() bool { return e.supports }
func (e *stubElicitor) Elicit(context.Context, mcp.ElicitationCreateParams) (mcp.ElicitationCreateResult, error) {
	e.called = true
	return e.result, e.err
}

func TestBuiltinsExposeSkillAndHideEnvPath(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "nanogate.yaml")
	envPath := filepath.Join(dir, ".env")
	if err := os.WriteFile(envPath, []byte("EXISTING=1\n"), 0o600); err != nil {
		t.Fatalf("write env: %v", err)
	}
	if err := os.WriteFile(cfgPath, []byte("gateway:\n  protocol: stdio\nmcp_servers: []\n"), 0o600); err != nil {
		t.Fatalf("write cfg: %v", err)
	}

	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	gw, err := NewWithOptions(cfg, logger, WithConfigWatch(cfgPath, 50*time.Millisecond, 10*time.Millisecond))
	if err != nil {
		t.Fatalf("NewWithOptions: %v", err)
	}

	// Simulate a registry reload; builtins must remain intact.
	gw.registry.ReplaceAll([]registry.ServerCapabilities{})

	ctx := context.Background()

	// 1. initialize instructions mention cfgPath and tool, never .env path.
	initResp, err := gw.router.Handle(ctx, mcp.Request{
		JSONRPC: "2.0",
		ID:      json.RawMessage(`1`),
		Method:  "initialize",
		Params:  json.RawMessage(`{"protocolVersion":"2025-03-26"}`),
	}, nil)
	if err != nil || initResp.Error != nil {
		t.Fatalf("initialize failed: resp=%+v err=%v", initResp, err)
	}
	var initRes mcp.InitializeResult
	if err := json.Unmarshal(initResp.Result, &initRes); err != nil {
		t.Fatalf("unmarshal initialize: %v", err)
	}
	if !strings.Contains(initRes.Instructions, cfgPath) {
		t.Errorf("Instructions missing config path %q: %s", cfgPath, initRes.Instructions)
	}
	if !strings.Contains(initRes.Instructions, SetEnvToolName) {
		t.Errorf("Instructions missing tool %q: %s", SetEnvToolName, initRes.Instructions)
	}
	if strings.Contains(initRes.Instructions, envPath) {
		t.Errorf("Instructions leaked .env path %q", envPath)
	}

	// 2. resources/read returns markdown skill with cfgPath and without envPath.
	readResp, err := gw.router.Handle(ctx, mcp.Request{
		JSONRPC: "2.0",
		ID:      json.RawMessage(`2`),
		Method:  "resources/read",
		Params:  json.RawMessage(`{"uri":"` + AddMCPSkillResourceURI + `"}`),
	}, nil)
	if err != nil || readResp.Error != nil {
		t.Fatalf("resources/read failed: resp=%+v err=%v", readResp, err)
	}
	var readRes mcp.ReadResourceResult
	if err := json.Unmarshal(readResp.Result, &readRes); err != nil {
		t.Fatalf("unmarshal read resource: %v", err)
	}
	if len(readRes.Contents) != 1 || !strings.Contains(readRes.Contents[0].Text, cfgPath) {
		t.Errorf("unexpected skill resource contents: %+v", readRes.Contents)
	}
	if strings.Contains(readRes.Contents[0].Text, envPath) {
		t.Errorf("skill resource leaked .env path %q", envPath)
	}

	// 3. prompts/get returns prompt with cfgPath and without envPath.
	promptResp, err := gw.router.Handle(ctx, mcp.Request{
		JSONRPC: "2.0",
		ID:      json.RawMessage(`3`),
		Method:  "prompts/get",
		Params:  json.RawMessage(`{"name":"` + AddMCPPromptName + `"}`),
	}, nil)
	if err != nil || promptResp.Error != nil {
		t.Fatalf("prompts/get failed: resp=%+v err=%v", promptResp, err)
	}
	var promptRes mcp.GetPromptResult
	if err := json.Unmarshal(promptResp.Result, &promptRes); err != nil {
		t.Fatalf("unmarshal prompt: %v", err)
	}
	if len(promptRes.Messages) != 1 || !strings.Contains(promptRes.Messages[0].Content.Text, cfgPath) {
		t.Errorf("unexpected prompt messages: %+v", promptRes.Messages)
	}
	if strings.Contains(promptRes.Messages[0].Content.Text, envPath) {
		t.Errorf("prompt leaked .env path %q", envPath)
	}

	// 4. tools/list includes nanogate_set_env.
	listResp, err := gw.router.Handle(ctx, mcp.Request{
		JSONRPC: "2.0",
		ID:      json.RawMessage(`4`),
		Method:  "tools/list",
	}, nil)
	if err != nil || listResp.Error != nil {
		t.Fatalf("tools/list failed: resp=%+v err=%v", listResp, err)
	}
	var listRes mcp.ListToolsResult
	if err := json.Unmarshal(listResp.Result, &listRes); err != nil {
		t.Fatalf("unmarshal tools/list: %v", err)
	}
	found := false
	for _, tool := range listRes.Tools {
		if tool.Name == SetEnvToolName {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("tools/list missing %q: %+v", SetEnvToolName, listRes.Tools)
	}
}

func TestSetEnvToolDirectAndElicitation(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "nanogate.yaml")
	envPath := filepath.Join(dir, ".env")
	if err := os.WriteFile(envPath, []byte("# existing\n"), 0o600); err != nil {
		t.Fatalf("write env: %v", err)
	}
	if err := os.WriteFile(cfgPath, []byte("gateway:\n  protocol: stdio\nmcp_servers: []\n"), 0o600); err != nil {
		t.Fatalf("write cfg: %v", err)
	}

	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	gw, err := NewWithOptions(cfg, logger, WithConfigWatch(cfgPath, 50*time.Millisecond, 10*time.Millisecond))
	if err != nil {
		t.Fatalf("NewWithOptions: %v", err)
	}

	// Ensure env vars are cleaned up after test.
	const directKey = "NANOGATE_TEST_DIRECT_SECRET"
	const elicitKey = "NANOGATE_TEST_ELICIT_SECRET"
	t.Cleanup(func() {
		_ = os.Unsetenv(directKey)
		_ = os.Unsetenv(elicitKey)
	})

	secret := "super-secret-value-123"
	rawCall, _ := json.Marshal(mcp.CallToolParams{
		Name:      SetEnvToolName,
		Arguments: json.RawMessage(`{"key":"` + directKey + `","value":"` + secret + `"}`),
	})
	resp, err := gw.router.Handle(context.Background(), mcp.Request{
		JSONRPC: "2.0",
		ID:      json.RawMessage(`10`),
		Method:  "tools/call",
		Params:  rawCall,
	}, nil)
	if err != nil || resp.Error != nil {
		t.Fatalf("tools/call failed: resp=%+v err=%v", resp, err)
	}
	var toolRes mcp.CallToolResult
	if err := json.Unmarshal(resp.Result, &toolRes); err != nil {
		t.Fatalf("unmarshal CallToolResult: %v", err)
	}
	if toolRes.IsError {
		t.Fatalf("unexpected tool error: %+v", toolRes.Content)
	}
	outText := toolRes.Content[0].Text
	if strings.Contains(outText, secret) {
		t.Errorf("tool output leaked secret value: %q", outText)
	}
	if strings.Contains(outText, envPath) {
		t.Errorf("tool output leaked .env path: %q", outText)
	}
	if got := os.Getenv(directKey); got != secret {
		t.Errorf("os.Getenv(%s) = %q, want %q", directKey, got, secret)
	}
	saved, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatalf("read env file: %v", err)
	}
	if !strings.Contains(string(saved), directKey+"="+secret) {
		t.Errorf("expected persisted key in .env, got:\n%s", saved)
	}

	// Elicitation fallback when value is omitted.
	el := &stubElicitor{
		supports: true,
		result: mcp.ElicitationCreateResult{
			Action:  "accept",
			Content: map[string]any{"value": "elicited-secret"},
		},
	}
	elCtx := northbound.WithElicitor(context.Background(), el)
	elCall, _ := json.Marshal(mcp.CallToolParams{
		Name:      SetEnvToolName,
		Arguments: json.RawMessage(`{"key":"` + elicitKey + `","description":"API token"}`),
	})
	resp2, err := gw.router.Handle(elCtx, mcp.Request{
		JSONRPC: "2.0",
		ID:      json.RawMessage(`11`),
		Method:  "tools/call",
		Params:  elCall,
	}, nil)
	if err != nil || resp2.Error != nil {
		t.Fatalf("elicited tools/call failed: resp=%+v err=%v", resp2, err)
	}
	if !el.called {
		t.Error("expected elicitor to be called when value is omitted")
	}
	if got := os.Getenv(elicitKey); got != "elicited-secret" {
		t.Errorf("os.Getenv(%s) = %q, want elicited-secret", elicitKey, got)
	}

	// Invalid key rejected.
	badCall, _ := json.Marshal(mcp.CallToolParams{
		Name:      SetEnvToolName,
		Arguments: json.RawMessage(`{"key":"BAD-KEY","value":"x"}`),
	})
	resp3, err := gw.router.Handle(context.Background(), mcp.Request{
		JSONRPC: "2.0",
		ID:      json.RawMessage(`12`),
		Method:  "tools/call",
		Params:  badCall,
	}, nil)
	if err != nil || resp3.Error != nil {
		t.Fatalf("bad key tools/call failed: resp=%+v err=%v", resp3, err)
	}
	var badRes mcp.CallToolResult
	if err := json.Unmarshal(resp3.Result, &badRes); err != nil {
		t.Fatalf("unmarshal bad result: %v", err)
	}
	if !badRes.IsError {
		t.Error("expected IsError=true for invalid key")
	}
}
