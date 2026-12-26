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

	// Wait briefly for the kernel to reap the killed grandchild.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(gcPID, 0); err != nil {
			return // grandchild is gone
		}
		time.Sleep(25 * time.Millisecond)
	}
	_ = syscall.Kill(gcPID, syscall.SIGKILL)
	t.Fatalf("grandchild process %d survived StdioClient.Close()", gcPID)
}
