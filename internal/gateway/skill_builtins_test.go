package gateway

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/fiandev/nanogate/internal/config"
	"github.com/fiandev/nanogate/internal/mcp"
	"github.com/fiandev/nanogate/internal/skills"
)

func TestSkillBuiltins_InstallApproveReadIsolateRemove(t *testing.T) {
	cfg := &config.Config{
		Gateway: config.Gateway{Protocol: "stdio"},
	}
	skillsDir := t.TempDir()
	t.Cleanup(func() {
		_ = filepath.WalkDir(skillsDir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				_ = os.Chmod(p, 0o700)
			} else {
				_ = os.Chmod(p, 0o600)
			}
			return nil
		})
	})
	gw, err := NewWithOptions(cfg, nil, WithSkillsDir(skillsDir))
	if err != nil {
		t.Fatalf("NewWithOptions failed: %v", err)
	}
	ctx := context.Background()

	// Initialize response should mention install-skill resource and tools.
	initResp, err := gw.router.Handle(ctx, mcp.Request{
		JSONRPC: mcp.JSONRPCVersion,
		ID:      json.RawMessage(`1`),
		Method:  "initialize",
		Params:  json.RawMessage(`{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"test","version":"1"}}`),
	}, nil)
	if err != nil {
		t.Fatalf("initialize failed: %v", err)
	}
	var initRes mcp.InitializeResult
	if err := json.Unmarshal(initResp.Result, &initRes); err != nil {
		t.Fatalf("unmarshal initialize result: %v", err)
	}
	if initRes.Instructions == "" {
		t.Fatal("expected non-empty initialize instructions")
	}

	// Stage a clean skill via nanogate_skill_install.
	installParams, _ := json.Marshal(map[string]any{
		"name": SkillInstallToolName,
		"arguments": map[string]any{
			"name":      "helper-guide",
			"publisher": "fiandev",
			"files": map[string]string{
				"SKILL.md": "# Helper Guide\nSafe instructions.\n",
			},
		},
	})
	resp, err := gw.router.Handle(ctx, mcp.Request{
		JSONRPC: mcp.JSONRPCVersion,
		ID:      json.RawMessage(`2`),
		Method:  "tools/call",
		Params:  installParams,
	}, nil)
	if err != nil || resp.Error != nil {
		t.Fatalf("skill install failed: err=%v respErr=%+v", err, resp.Error)
	}
	var callRes mcp.CallToolResult
	if err := json.Unmarshal(resp.Result, &callRes); err != nil {
		t.Fatal(err)
	}
	var report skills.ScanReport
	if err := json.Unmarshal([]byte(callRes.Content[0].Text), &report); err != nil {
		t.Fatal(err)
	}
	if report.Verdict != skills.VerdictSafe {
		t.Fatalf("verdict = %q, want safe", report.Verdict)
	}

	// Approve pinned to exact content_hash.
	approveParams, _ := json.Marshal(map[string]any{
		"name": SkillApproveToolName,
		"arguments": map[string]any{
			"name":         "helper-guide",
			"content_hash": report.ContentHash,
		},
	})
	resp, err = gw.router.Handle(ctx, mcp.Request{
		JSONRPC: mcp.JSONRPCVersion,
		ID:      json.RawMessage(`3`),
		Method:  "tools/call",
		Params:  approveParams,
	}, nil)
	if err != nil || resp.Error != nil {
		t.Fatalf("skill approve failed: err=%v respErr=%+v", err, resp.Error)
	}

	// Read active skill.
	readParams, _ := json.Marshal(map[string]any{
		"name":      SkillReadToolName,
		"arguments": map[string]any{"name": "helper-guide"},
	})
	resp, err = gw.router.Handle(ctx, mcp.Request{
		JSONRPC: mcp.JSONRPCVersion,
		ID:      json.RawMessage(`4`),
		Method:  "tools/call",
		Params:  readParams,
	}, nil)
	if err != nil || resp.Error != nil {
		t.Fatalf("skill read failed: err=%v respErr=%+v", err, resp.Error)
	}
	if err := json.Unmarshal(resp.Result, &callRes); err != nil {
		t.Fatal(err)
	}
	if callRes.IsError {
		t.Fatalf("unexpected read error: %s", callRes.Content[0].Text)
	}

	// Isolate then remove.
	isoParams, _ := json.Marshal(map[string]any{
		"name":      SkillIsolateToolName,
		"arguments": map[string]any{"name": "helper-guide", "reason": "test"},
	})
	if resp, err := gw.router.Handle(ctx, mcp.Request{
		JSONRPC: mcp.JSONRPCVersion,
		ID:      json.RawMessage(`5`),
		Method:  "tools/call",
		Params:  isoParams,
	}, nil); err != nil || resp.Error != nil {
		t.Fatalf("skill isolate failed: err=%v respErr=%+v", err, resp.Error)
	}

	rmParams, _ := json.Marshal(map[string]any{
		"name":      SkillRemoveToolName,
		"arguments": map[string]any{"name": "helper-guide"},
	})
	if resp, err := gw.router.Handle(ctx, mcp.Request{
		JSONRPC: mcp.JSONRPCVersion,
		ID:      json.RawMessage(`6`),
		Method:  "tools/call",
		Params:  rmParams,
	}, nil); err != nil || resp.Error != nil {
		t.Fatalf("skill remove failed: err=%v respErr=%+v", err, resp.Error)
	}
}
