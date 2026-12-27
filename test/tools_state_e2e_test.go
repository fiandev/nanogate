package test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fiandev/nanogate/internal/child"
	"github.com/fiandev/nanogate/internal/config"
	"github.com/fiandev/nanogate/internal/gateway"
	"github.com/fiandev/nanogate/internal/mcp"
	"github.com/fiandev/nanogate/internal/registry"
)

func TestE2EToolsStateWarmStartAndCLIRefresh(t *testing.T) {
	t.Setenv("NANOGATE_TEST_HELPER", "1")
	dir := t.TempDir()
	marker := filepath.Join(dir, "alpha.spawns")
	cfgPath := filepath.Join(dir, "nanogate.yaml")
	statePath := registry.DefaultToolsStatePath(cfgPath)

	// Build nanogate binary into temp dir to exercise real `nanogate tools refresh`.
	binPath := filepath.Join(dir, "nanogate")
	buildCmd := exec.Command("go", "build", "-o", binPath, "../cmd/nanogate")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("go build nanogate: %v\n%s", err, out)
	}

	cfgYAML := fmt.Sprintf(`gateway:
  protocol: http
  listen: "%s"
  auth_token: "tok"
  optimization:
    idle_timeout_seconds: 60

mcp_servers:
  - name: alpha
    protocol: stdio
    command: "env"
    args: ["NANOGATE_TEST_HELPER=1", %q, "-test.run=^TestHelperMCPServer$", "--", "alpha", %q, "-"]
`, freeAddr(t), os.Args[0], marker)

	if err := os.WriteFile(cfgPath, []byte(cfgYAML), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	// 1. Run `nanogate tools refresh` -> spawns once, saves state, kills subprocess immediately.
	refreshCmd := exec.Command(binPath, "tools", "refresh", "-config", cfgPath)
	out, err := refreshCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("nanogate tools refresh failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "alpha") || !strings.Contains(string(out), "ok") {
		t.Fatalf("unexpected tools refresh output:\n%s", out)
	}
	if got := spawnCount(t, marker); got != 1 {
		t.Fatalf("after tools refresh: spawnCount = %d, want 1", got)
	}
	if _, err := os.Stat(statePath); err != nil {
		t.Fatalf("expected tools state file at %s: %v", statePath, err)
	}

	// 2. Start gateway with the same config -> 0 new spawns on startup AND tools/list!
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	gw, err := gateway.NewWithOptions(cfg, testLogger(), gateway.WithConfigPath(cfgPath))
	if err != nil {
		t.Fatalf("gateway.NewWithOptions: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		errCh <- gw.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		if runErr := <-errCh; runErr != nil {
			t.Errorf("gateway.Run exited with error: %v", runErr)
		}
	})

	baseURL := "http://" + cfg.Gateway.Listen
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get(baseURL + "/health")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}

	if got := spawnCount(t, marker); got != 1 {
		t.Fatalf("warm start spawned child unexpectedly: spawnCount = %d, want 1", got)
	}
	waitForState(t, gw.Manager(), "alpha", child.StateStopped, time.Second)

	// tools/list returns cached tools without spawning.
	status, listResp := postMCP(t, baseURL, "tok", mcp.Request{
		JSONRPC: mcp.JSONRPCVersion,
		ID:      json.RawMessage("1"),
		Method:  "tools/list",
	})
	if status != http.StatusOK || listResp.Error != nil {
		t.Fatalf("tools/list failed: status=%d err=%v", status, listResp.Error)
	}
	if !strings.Contains(string(listResp.Result), `"echo"`) {
		t.Fatalf("expected cached echo tool in tools/list, got %s", listResp.Result)
	}
	if got := spawnCount(t, marker); got != 1 {
		t.Fatalf("tools/list spawned child unexpectedly: spawnCount = %d, want 1", got)
	}

	// First tools/call actually spawns the child (spawnCount 1 -> 2).
	status, callResp := postMCP(t, baseURL, "tok", mcp.Request{
		JSONRPC: mcp.JSONRPCVersion,
		ID:      json.RawMessage("2"),
		Method:  "tools/call",
		Params:  json.RawMessage(`{"name":"echo","arguments":{"msg":"lazy"}}`),
	})
	if status != http.StatusOK || callResp.Error != nil {
		t.Fatalf("tools/call failed: status=%d err=%v", status, callResp.Error)
	}
	if got := spawnCount(t, marker); got != 2 {
		t.Fatalf("after first tools/call: spawnCount = %d, want 2", got)
	}
}

func TestE2EToolsRefreshPartialFailureExitsZero(t *testing.T) {
	t.Setenv("NANOGATE_TEST_HELPER", "1")
	dir := t.TempDir()
	marker := filepath.Join(dir, "alpha.spawns")
	cfgPath := filepath.Join(dir, "nanogate.yaml")
	statePath := registry.DefaultToolsStatePath(cfgPath)

	binPath := filepath.Join(dir, "nanogate")
	buildCmd := exec.Command("go", "build", "-o", binPath, "../cmd/nanogate")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("go build nanogate: %v\n%s", err, out)
	}

	cfgYAML := fmt.Sprintf(`gateway:
  protocol: http
  listen: "%s"
  auth_token: "tok"
  optimization:
    idle_timeout_seconds: 60

mcp_servers:
  - name: alpha
    protocol: stdio
    command: "env"
    args: ["NANOGATE_TEST_HELPER=1", %q, "-test.run=^TestHelperMCPServer$", "--", "alpha", %q, "-"]
  - name: offline
    protocol: http
    url: "http://127.0.0.1:1/mcp"
`, freeAddr(t), os.Args[0], marker)

	if err := os.WriteFile(cfgPath, []byte(cfgYAML), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	refreshCmd := exec.Command(binPath, "tools", "refresh", "-config", cfgPath, "-timeout", "2s")
	out, err := refreshCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("nanogate tools refresh should exit 0 on partial failure, got %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "alpha") || !strings.Contains(string(out), "offline") {
		t.Fatalf("unexpected tools refresh output:\n%s", out)
	}
	if !strings.Contains(string(out), "tools refresh completed with errors") {
		t.Fatalf("expected error summary on stderr, got:\n%s", out)
	}
	if _, err := os.Stat(statePath); err != nil {
		t.Fatalf("expected tools state file at %s: %v", statePath, err)
	}
}

func TestE2EToolsRefreshVerboseLogs(t *testing.T) {
	t.Setenv("NANOGATE_TEST_HELPER", "1")
	dir := t.TempDir()
	marker := filepath.Join(dir, "alpha.spawns")
	cfgPath := filepath.Join(dir, "nanogate.yaml")

	binPath := filepath.Join(dir, "nanogate")
	buildCmd := exec.Command("go", "build", "-o", binPath, "../cmd/nanogate")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("go build nanogate: %v\n%s", err, out)
	}

	cfgYAML := fmt.Sprintf(`gateway:
  protocol: http
  listen: "%s"
  auth_token: "tok"
  optimization:
    idle_timeout_seconds: 60

mcp_servers:
  - name: alpha
    protocol: stdio
    command: "env"
    args: ["NANOGATE_TEST_HELPER=1", %q, "-test.run=^TestHelperMCPServer$", "--", "alpha", %q, "-"]
`, freeAddr(t), os.Args[0], marker)

	if err := os.WriteFile(cfgPath, []byte(cfgYAML), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	refreshCmd := exec.Command(binPath, "tools", "refresh", "-config", cfgPath, "-verbose")
	out, err := refreshCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("nanogate tools refresh -verbose failed: %v\n%s", err, out)
	}
	for _, want := range []string{"using config", "starting tools refresh", "refreshing server", "probe starting", "probe call", "refreshed server", "tools refresh complete"} {
		if !strings.Contains(string(out), want) {
			t.Fatalf("expected verbose output to contain %q, got:\n%s", want, out)
		}
	}
}
