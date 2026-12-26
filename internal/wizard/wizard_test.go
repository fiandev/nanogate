package wizard

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fiandev/nanogate/internal/config"
)

func TestWizard_QuickSetupStdio(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "nanogate.yaml")

	// Simulate user input:
	// 1 -> Quick Setup
	// <enter> -> default config path
	// 1 -> stdio mode
	// 1 -> Filesystem preset
	// /tmp -> allowed dir
	// <enter> -> default name (local_filesystem)
	// fs_ -> prefix
	// n -> no more servers
	// 300 -> idle timeout
	// n -> no token saver
	input := strings.Join([]string{
		"1",
		"",
		"1",
		"1",
		"/tmp",
		"",
		"fs_",
		"n",
		"300",
		"n",
	}, "\n") + "\n"

	var out bytes.Buffer
	w := New(Options{
		In:         strings.NewReader(input),
		Out:        &out,
		ConfigPath: cfgPath,
		Version:    "v0.1.0",
		Executable: "/usr/local/bin/nanogate",
		NoColor:    true,
	})

	if err := w.Run(context.Background()); err != nil {
		t.Fatalf("Wizard.Run failed: %v\noutput:\n%s", err, out.String())
	}

	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("generated config failed validation: %v", err)
	}
	if cfg.Gateway.Protocol != "stdio" {
		t.Fatalf("protocol = %q, want stdio", cfg.Gateway.Protocol)
	}
	if len(cfg.MCPServers) != 1 || cfg.MCPServers[0].Name != "local_filesystem" {
		t.Fatalf("unexpected servers: %+v", cfg.MCPServers)
	}
	if !strings.Contains(out.String(), "How to Use NanoGate") {
		t.Fatalf("expected tutorial output, got:\n%s", out.String())
	}
	if !strings.Contains(out.String(), `"command": "/usr/local/bin/nanogate"`) {
		t.Fatalf("expected client JSON snippet in output, got:\n%s", out.String())
	}
}

func TestWizard_QuickSetupHTTPWithGeneratedToken(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "nanogate.yaml")

	// 1 -> Quick Setup
	// <enter> -> default config path
	// 2 -> http mode
	// :9090 -> listen
	// y -> generate Bearer token in .env
	// 5 -> Custom http server
	// my_remote -> name
	// https://mcp.example.com/mcp -> URL
	// rem_ -> prefix
	// secret-remote-tok -> Bearer token
	// n -> no more servers
	// 120 -> idle timeout
	// n -> no token saver
	input := strings.Join([]string{
		"1",
		"",
		"2",
		":9090",
		"y",
		"5",
		"my_remote",
		"https://mcp.example.com/mcp",
		"rem_",
		"secret-remote-tok",
		"n",
		"120",
		"n",
	}, "\n") + "\n"

	var out bytes.Buffer
	w := New(Options{
		In:         strings.NewReader(input),
		Out:        &out,
		ConfigPath: cfgPath,
		Version:    "v0.1.0",
		NoColor:    true,
	})

	if err := w.Run(context.Background()); err != nil {
		t.Fatalf("Wizard.Run failed: %v", err)
	}

	envRaw, err := os.ReadFile(filepath.Join(tmpDir, ".env"))
	if err != nil {
		t.Fatalf("expected .env file to be created: %v", err)
	}
	if !strings.Contains(string(envRaw), "GATEWAY_TOKEN=") || !strings.Contains(string(envRaw), "MY_REMOTE_TOKEN=secret-remote-tok") {
		t.Fatalf("unexpected .env contents:\n%s", string(envRaw))
	}

	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("generated HTTP config failed validation: %v", err)
	}
	if cfg.Gateway.Protocol != "http" || cfg.Gateway.Listen != ":9090" {
		t.Fatalf("unexpected gateway config: %+v", cfg.Gateway)
	}
}

func TestWizard_InteractiveTutorialAndExit(t *testing.T) {
	// 2 -> Interactive Tutorial, 4x Enter for 4 pages, then q to exit.
	input := "2\n\n\n\n\nq\n"
	var out bytes.Buffer
	w := New(Options{
		In:      strings.NewReader(input),
		Out:     &out,
		Version: "v0.1.0",
		NoColor: true,
	})

	if err := w.Run(context.Background()); err != nil {
		t.Fatalf("Wizard.Run tutorial failed: %v", err)
	}
	s := out.String()
	for _, want := range []string{
		"How NanoGate Saves RAM",
		"Connecting Your AI Client",
		"Secrets, .env & Built-in Tools",
		"Essential Commands Cheat Sheet",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("tutorial output missing %q", want)
		}
	}
}
