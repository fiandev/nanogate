//go:build !windows

package southbound

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/fiandev/nanogate/internal/config"
)

func TestStdioClientCloseKillsProcessTree(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "grandchild.pid")
	script := `
sleep 60 &
echo $! > "` + pidFile + `"
read -r line
id=$(echo "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2024-11-05","capabilities":{},"serverInfo":{"name":"tree","version":"1.0"}}}\n' "$id"
while read -r _; do :; done
sleep 5
`
	cfg := config.Server{
		Name:     "tree",
		Protocol: "stdio",
		Command:  "sh",
		Args:     []string{"-c", script},
	}

	client := NewStdioClient(cfg, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := client.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}

	raw, err := os.ReadFile(pidFile)
	if err != nil {
		_ = client.Close()
		t.Fatalf("read grandchild pid: %v", err)
	}
	gcPID, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || gcPID <= 0 {
		_ = client.Close()
		t.Fatalf("invalid grandchild pid %q: %v", string(raw), err)
	}

	// Ensure grandchild is alive before Close.
	if err := syscall.Kill(gcPID, 0); err != nil {
		_ = client.Close()
		t.Fatalf("expected grandchild %d to be alive before Close: %v", gcPID, err)
	}

	if err := client.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Wait briefly for the kernel to terminate the grandchild (ignoring zombie state
	// when the test environment's PID 1 has not yet reaped it).
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !isProcessAlive(gcPID) {
			return // grandchild is gone or zombie
		}
		time.Sleep(25 * time.Millisecond)
	}
	_ = syscall.Kill(gcPID, syscall.SIGKILL)
	t.Fatalf("grandchild process %d survived StdioClient.Close()", gcPID)
}

func isProcessAlive(pid int) bool {
	if err := syscall.Kill(pid, 0); err != nil {
		return false
	}
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return true
	}
	// Format: pid (comm) state ...
	if idx := strings.LastIndexByte(string(data), ')'); idx >= 0 && idx+2 < len(data) {
		return data[idx+2] != 'Z'
	}
	return true
}

func TestStdioClientCloseSendsSIGTERMBeforeSIGKILL(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "sigterm.ran")
	script := `
trap 'echo ok > "` + marker + `"; exit 0' TERM
read -r line
id=$(echo "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2024-11-05","capabilities":{},"serverInfo":{"name":"term","version":"1.0"}}}\n' "$id"
while read -r _; do :; done
sleep 5
`
	cfg := config.Server{
		Name:     "term",
		Protocol: "stdio",
		Command:  "sh",
		Args:     []string{"-c", script},
	}

	client := NewStdioClient(cfg, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := client.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	raw, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("expected SIGTERM handler marker file %s: %v", marker, err)
	}
	if strings.TrimSpace(string(raw)) != "ok" {
		t.Fatalf("marker content = %q, want ok", string(raw))
	}
}

func TestStdioClientCloseAfterStdoutEOFKillsProcessTree(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "grandchild.pid")
	script := `
sleep 60 &
echo $! > "` + pidFile + `"
read -r line
id=$(echo "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2024-11-05","capabilities":{},"serverInfo":{"name":"eof","version":"1.0"}}}\n' "$id"
read -r _
exec 1>&-
sleep 60
`
	cfg := config.Server{
		Name:     "eof",
		Protocol: "stdio",
		Command:  "sh",
		Args:     []string{"-c", script},
	}

	client := NewStdioClient(cfg, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := client.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}

	raw, err := os.ReadFile(pidFile)
	if err != nil {
		_ = client.Close()
		t.Fatalf("read grandchild pid: %v", err)
	}
	gcPID, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || gcPID <= 0 {
		_ = client.Close()
		t.Fatalf("invalid grandchild pid %q: %v", string(raw), err)
	}

	// Wait for readStdout to observe EOF and mark client closed before Close() runs.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		client.mu.Lock()
		isClosed := client.closed
		client.mu.Unlock()
		if isClosed {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	if err := client.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !isProcessAlive(gcPID) {
			return // grandchild is gone or zombie
		}
		time.Sleep(25 * time.Millisecond)
	}
	_ = syscall.Kill(gcPID, syscall.SIGKILL)
	t.Fatalf("grandchild process %d survived Close() after stdout EOF", gcPID)
}

func TestStdioClientCloseKillsSeparatePGIDChild(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "detached_pgid.pid")
	script := `
setsid sh -c 'echo $$ > "` + pidFile + `"; exec sleep 60' &
while [ ! -s "` + pidFile + `" ]; do sleep 0.01; done
read -r line
id=$(echo "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2024-11-05","capabilities":{},"serverInfo":{"name":"pgid","version":"1.0"}}}\n' "$id"
while read -r _; do :; done
sleep 5
`
	cfg := config.Server{
		Name:     "pgid",
		Protocol: "stdio",
		Command:  "sh",
		Args:     []string{"-c", script},
	}

	client := NewStdioClient(cfg, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := client.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}

	raw, err := os.ReadFile(pidFile)
	if err != nil {
		_ = client.Close()
		t.Fatalf("read detached pid: %v", err)
	}
	gcPID, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || gcPID <= 0 {
		_ = client.Close()
		t.Fatalf("invalid detached pid %q: %v", string(raw), err)
	}
	if !isProcessAlive(gcPID) {
		_ = client.Close()
		t.Fatalf("expected detached child %d to be alive before Close", gcPID)
	}

	if err := client.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !isProcessAlive(gcPID) {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	_ = syscall.Kill(gcPID, syscall.SIGKILL)
	t.Fatalf("separate-PGID child %d survived StdioClient.Close()", gcPID)
}
