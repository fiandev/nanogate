// Package wizard provides an interactive terminal UI (TUI) for learning
// NanoGate, generating nanogate.yaml configurations, and connecting MCP clients.
package wizard

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/fiandev/nanogate/internal/config"
)

// Options configures a Wizard session.
type Options struct {
	In         io.Reader
	Out        io.Writer
	ConfigPath string // optional initial config path (defaults to ./nanogate.yaml)
	Version    string
	Executable string // optional override for client JSON snippet
	NoColor    bool
}

// Wizard runs the interactive NanoGate setup & tutorial TUI.
type Wizard struct {
	in         *bufio.Reader
	out        io.Writer
	cfgPath    string
	version    string
	executable string
	color      bool
}

// New creates a new Wizard instance with sensible defaults.
func New(opts Options) *Wizard {
	in := opts.In
	if in == nil {
		in = os.Stdin
	}
	out := opts.Out
	if out == nil {
		out = os.Stdout
	}
	cfgPath := strings.TrimSpace(opts.ConfigPath)
	if cfgPath == "" {
		cfgPath = "nanogate.yaml"
	}
	ver := strings.TrimSpace(opts.Version)
	if ver == "" {
		ver = "dev"
	}
	exe := strings.TrimSpace(opts.Executable)
	if exe == "" {
		if p, err := os.Executable(); err == nil && p != "" {
			exe = p
		} else {
			exe = "nanogate"
		}
	}

	useColor := !opts.NoColor && os.Getenv("NO_COLOR") == "" && isTerminal(out)

	return &Wizard{
		in:         bufio.NewReader(in),
		out:        out,
		cfgPath:    cfgPath,
		version:    ver,
		executable: exe,
		color:      useColor,
	}
}

func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	st, err := f.Stat()
	if err != nil {
		return false
	}
	return (st.Mode() & os.ModeCharDevice) != 0
}

// Run starts the interactive TUI loop until the user exits or context is cancelled.
func (w *Wizard) Run(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		w.renderHeader()
		w.println("")
		w.println(w.bold("Choose an option:"))
		w.println("  " + w.cyan("[1]") + " Quick Setup (Recommended) — create nanogate.yaml & client config")
		w.println("  " + w.cyan("[2]") + " Interactive Tutorial      — learn how NanoGate works in 4 short pages")
		w.println("  " + w.cyan("[3]") + " Add MCP Server            — append a server to an existing config")
		w.println("  " + w.cyan("[q]") + " Exit")
		w.println("")

		choice, err := w.prompt("Select [1/2/3/q]", "1")
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}

		switch strings.ToLower(strings.TrimSpace(choice)) {
		case "1", "setup", "quick":
			if err := w.runQuickSetup(ctx); err != nil {
				if errors.Is(err, errBackToMenu) {
					continue
				}
				return err
			}
			return nil
		case "2", "tutorial", "tour":
			if err := w.runTutorial(ctx); err != nil {
				return err
			}
		case "3", "add":
			if err := w.runAddServer(ctx); err != nil {
				if errors.Is(err, errBackToMenu) {
					continue
				}
				return err
			}
			return nil
		case "q", "quit", "exit":
			w.println("\nBye! Run `nanogate wizard` anytime you need help.")
			return nil
		default:
			w.println(w.yellow("Invalid choice. Please enter 1, 2, 3, or q."))
		}
	}
}

var errBackToMenu = errors.New("back to menu")

func (w *Wizard) renderHeader() {
	title := fmt.Sprintf("NanoGate Setup & Tutorial Wizard (%s)", w.version)
	border := strings.Repeat("─", len(title)+4)
	w.println("")
	w.println(w.cyan("┌" + border + "┐"))
	w.println(w.cyan("│  ") + w.bold(title) + w.cyan("  │"))
	w.println(w.cyan("└" + border + "┘"))
	w.println(w.dim("  One MCP endpoint for all your MCP servers, with a tiny RAM footprint."))
	w.println(w.dim("  • Lazy-loads stdio servers on first tool call & stops them when idle"))
	w.println(w.dim("  • Serves tools/list from cache without waking stopped servers"))
}

func (w *Wizard) runQuickSetup(ctx context.Context) error {
	w.println("")
	w.stepBanner(1, 4, "Config File Location")

	cfgPath, err := w.prompt("Path to write config", w.cfgPath)
	if err != nil {
		return err
	}
	if cfgPath == "" {
		cfgPath = w.cfgPath
	}

	if st, err := os.Stat(cfgPath); err == nil && !st.IsDir() {
		w.println(w.yellow(fmt.Sprintf("  File %q already exists.", cfgPath)))
		w.println("  " + w.cyan("[1]") + " Overwrite with a fresh config")
		w.println("  " + w.cyan("[2]") + " Add a server to the existing config")
		w.println("  " + w.cyan("[b]") + " Back to menu")
		act, err := w.prompt("Select [1/2/b]", "2")
		if err != nil {
			return err
		}
		switch strings.ToLower(strings.TrimSpace(act)) {
		case "1":
			// continue with overwrite
		case "2":
			w.cfgPath = cfgPath
			return w.runAddServer(ctx)
		default:
			return errBackToMenu
		}
	}

	w.println("")
	w.stepBanner(2, 4, "Gateway Mode (Northbound)")
	w.println("  How will your LLM client (Claude Desktop, Cursor, etc.) connect?")
	w.println("  " + w.cyan("[1]") + " stdio (Recommended) — local AI apps launch NanoGate directly")
	w.println("  " + w.cyan("[2]") + " http                — expose HTTP/SSE endpoint (/mcp, /sse)")

	modeChoice, err := w.prompt("Select [1/2]", "1")
	if err != nil {
		return err
	}

	cfg := &config.Config{
		Gateway: config.Gateway{
			Protocol: "stdio",
			Optimization: config.Optimization{
				IdleTimeoutSeconds: 300,
			},
		},
	}

	envSecrets := make(map[string]string)

	if strings.TrimSpace(modeChoice) == "2" {
		cfg.Gateway.Protocol = "http"
		listen, err := w.prompt("Listen address", ":8080")
		if err != nil {
			return err
		}
		cfg.Gateway.Listen = listen

		genToken, err := w.promptBool("Generate a Bearer auth token in .env? (recommended)", true)
		if err != nil {
			return err
		}
		if genToken {
			tok, err := randomHexToken(24)
			if err != nil {
				return err
			}
			cfg.Gateway.AuthToken = "${GATEWAY_TOKEN}"
			envSecrets["GATEWAY_TOKEN"] = tok
		}
	}

	w.println("")
	w.stepBanner(3, 4, "Add Downstream MCP Servers")
	w.println("  Pick from common presets or add a custom stdio/http MCP server.")

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		srv, secrets, done, err := w.promptServer(len(cfg.MCPServers))
		if err != nil {
			return err
		}
		if done {
			break
		}
		cfg.MCPServers = append(cfg.MCPServers, srv)
		for k, v := range secrets {
			envSecrets[k] = v
		}
		w.println(w.green(fmt.Sprintf("  ✓ Added %q (%s)", srv.Name, srv.Protocol)))
		more, err := w.promptBool("Add another MCP server?", false)
		if err != nil {
			return err
		}
		if !more {
			break
		}
	}

	if len(cfg.MCPServers) == 0 {
		w.println(w.yellow("  No servers added — adding default local_filesystem (/tmp) example."))
		cfg.MCPServers = append(cfg.MCPServers, config.Server{
			Name:            "local_filesystem",
			Protocol:        "stdio",
			Command:         "npx",
			Args:            []string{"-y", "@modelcontextprotocol/server-filesystem", "/tmp"},
			NamespacePrefix: "fs_",
		})
	}

	w.println("")
	w.stepBanner(4, 4, "RAM Optimization & Save")
	idleStr, err := w.prompt("Idle timeout in seconds (0 = keep alive)", "300")
	if err != nil {
		return err
	}
	if sec, err := strconv.Atoi(strings.TrimSpace(idleStr)); err == nil && sec >= 0 {
		cfg.Gateway.Optimization.IdleTimeoutSeconds = sec
	}

	enableTS, err := w.promptBool("Enable Token Saver (compacts large tool outputs via rtk)?", false)
	if err != nil {
		return err
	}
	if enableTS {
		cfg.Gateway.Optimization.TokenSaver = config.TokenSaver{
			Enabled:  true,
			Provider: "rtk",
			Edition:  "oss",
		}
	}

	if err := w.saveConfigAndEnv(cfgPath, cfg, envSecrets); err != nil {
		return err
	}

	w.renderNextSteps(cfgPath, cfg)
	return nil
}

func (w *Wizard) runAddServer(ctx context.Context) error {
	w.println("")
	w.stepBanner(1, 2, "Load Existing Config")

	cfgPath, err := w.prompt("Path to nanogate.yaml", w.cfgPath)
	if err != nil {
		return err
	}
	if cfgPath == "" {
		cfgPath = w.cfgPath
	}

	for _, envPath := range config.EnvPaths(cfgPath) {
		_ = config.LoadDotEnv(envPath)
	}

	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		return fmt.Errorf("read %s: %w", cfgPath, err)
	}
	var cfg config.Config
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		return fmt.Errorf("parse %s: %w", cfgPath, err)
	}

	w.println("")
	w.stepBanner(2, 2, "Choose Server to Add")
	envSecrets := make(map[string]string)

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		srv, secrets, done, err := w.promptServer(len(cfg.MCPServers))
		if err != nil {
			return err
		}
		if done {
			if len(envSecrets) == 0 {
				return errBackToMenu
			}
			break
		}
		cfg.MCPServers = append(cfg.MCPServers, srv)
		for k, v := range secrets {
			envSecrets[k] = v
		}
		w.println(w.green(fmt.Sprintf("  ✓ Added %q (%s)", srv.Name, srv.Protocol)))
		more, err := w.promptBool("Add another server?", false)
		if err != nil {
			return err
		}
		if !more {
			break
		}
	}

	if err := w.saveConfigAndEnv(cfgPath, &cfg, envSecrets); err != nil {
		return err
	}
	w.renderNextSteps(cfgPath, &cfg)
	return nil
}

func (w *Wizard) promptServer(existingCount int) (config.Server, map[string]string, bool, error) {
	secrets := make(map[string]string)
	w.println("")
	w.println("  " + w.cyan("[1]") + " Filesystem   (npx @modelcontextprotocol/server-filesystem)")
	w.println("  " + w.cyan("[2]") + " Fetch / Web  (uvx mcp-server-fetch)")
	w.println("  " + w.cyan("[3]") + " GitHub       (npx @modelcontextprotocol/server-github)")
	w.println("  " + w.cyan("[4]") + " Custom stdio (any local command)")
	w.println("  " + w.cyan("[5]") + " Custom http  (any remote MCP URL)")
	if existingCount > 0 {
		w.println("  " + w.cyan("[0]") + " Done adding servers")
	} else {
		w.println("  " + w.cyan("[0]") + " Skip (use minimal filesystem example)")
	}

	choice, err := w.prompt("Select server preset", "1")
	if err != nil {
		return config.Server{}, nil, false, err
	}

	switch strings.TrimSpace(choice) {
	case "0", "done", "skip":
		return config.Server{}, nil, true, nil

	case "1":
		dir, err := w.prompt("Allowed directory path", "/tmp")
		if err != nil {
			return config.Server{}, nil, false, err
		}
		name, err := w.prompt("Server name", "local_filesystem")
		if err != nil {
			return config.Server{}, nil, false, err
		}
		prefix, err := w.prompt("Namespace prefix (optional, e.g. fs_)", "fs_")
		if err != nil {
			return config.Server{}, nil, false, err
		}
		return config.Server{
			Name:            name,
			Protocol:        "stdio",
			Command:         "npx",
			Args:            []string{"-y", "@modelcontextprotocol/server-filesystem", dir},
			NamespacePrefix: prefix,
		}, secrets, false, nil

	case "2":
		name, err := w.prompt("Server name", "fetch")
		if err != nil {
			return config.Server{}, nil, false, err
		}
		prefix, err := w.prompt("Namespace prefix (optional, e.g. fetch_)", "fetch_")
		if err != nil {
			return config.Server{}, nil, false, err
		}
		return config.Server{
			Name:            name,
			Protocol:        "stdio",
			Command:         "uvx",
			Args:            []string{"mcp-server-fetch"},
			NamespacePrefix: prefix,
		}, secrets, false, nil

	case "3":
		name, err := w.prompt("Server name", "github")
		if err != nil {
			return config.Server{}, nil, false, err
		}
		prefix, err := w.prompt("Namespace prefix (optional, e.g. gh_)", "gh_")
		if err != nil {
			return config.Server{}, nil, false, err
		}
		token, err := w.prompt("GitHub PAT (saved to .env, leave blank to set later)", "")
		if err != nil {
			return config.Server{}, nil, false, err
		}
		if token != "" {
			secrets["GITHUB_PERSONAL_ACCESS_TOKEN"] = token
		}
		return config.Server{
			Name:     name,
			Protocol: "stdio",
			Command:  "npx",
			Args:     []string{"-y", "@modelcontextprotocol/server-github"},
			Env: map[string]string{
				"GITHUB_PERSONAL_ACCESS_TOKEN": "${GITHUB_PERSONAL_ACCESS_TOKEN}",
			},
			NamespacePrefix: prefix,
		}, secrets, false, nil

	case "4":
		name, err := w.prompt("Server name", fmt.Sprintf("server_%d", existingCount+1))
		if err != nil {
			return config.Server{}, nil, false, err
		}
		cmd, err := w.prompt("Command (e.g. npx, uvx, python3, node)", "")
		if err != nil {
			return config.Server{}, nil, false, err
		}
		argsLine, err := w.prompt("Arguments (space-separated, optional)", "")
		if err != nil {
			return config.Server{}, nil, false, err
		}
		prefix, err := w.prompt("Namespace prefix (optional)", "")
		if err != nil {
			return config.Server{}, nil, false, err
		}
		var args []string
		if strings.TrimSpace(argsLine) != "" {
			args = strings.Fields(argsLine)
		}
		return config.Server{
			Name:            name,
			Protocol:        "stdio",
			Command:         cmd,
			Args:            args,
			NamespacePrefix: prefix,
		}, secrets, false, nil

	case "5":
		name, err := w.prompt("Server name", fmt.Sprintf("remote_%d", existingCount+1))
		if err != nil {
			return config.Server{}, nil, false, err
		}
		u, err := w.prompt("Remote MCP URL (e.g. https://mcp.example.com/mcp)", "")
		if err != nil {
			return config.Server{}, nil, false, err
		}
		prefix, err := w.prompt("Namespace prefix (optional)", "")
		if err != nil {
			return config.Server{}, nil, false, err
		}
		token, err := w.prompt("Bearer token (saved to .env, optional)", "")
		if err != nil {
			return config.Server{}, nil, false, err
		}
		srv := config.Server{
			Name:            name,
			Protocol:        "http",
			URL:             u,
			NamespacePrefix: prefix,
		}
		if token != "" {
			envKey := strings.ToUpper(strings.ReplaceAll(name, "-", "_")) + "_TOKEN"
			secrets[envKey] = token
			srv.AuthToken = "${" + envKey + "}"
		}
		return srv, secrets, false, nil

	default:
		w.println(w.yellow("  Unknown preset, please choose 1-5 or 0."))
		return w.promptServer(existingCount)
	}
}

func (w *Wizard) saveConfigAndEnv(cfgPath string, cfg *config.Config, envSecrets map[string]string) error {
	if len(envSecrets) > 0 {
		envPath := config.ResolveEnvWritePath(cfgPath)
		for k, v := range envSecrets {
			if err := config.UpsertDotEnv(envPath, k, v); err != nil {
				return fmt.Errorf("write %s to %s: %w", k, envPath, err)
			}
			_ = os.Setenv(k, v)
		}
		w.println(w.green(fmt.Sprintf("  ✓ Saved %d secret(s) to %s (0600)", len(envSecrets), envPath)))
	}

	if dir := filepath.Dir(cfgPath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create config directory: %w", err)
		}
	}

	data, err := yaml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("marshal yaml: %w", err)
	}
	if err := os.WriteFile(cfgPath, data, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", cfgPath, err)
	}
	w.println(w.green(fmt.Sprintf("  ✓ Wrote %s", cfgPath)))

	// Validate right away using config.Load so users get immediate feedback.
	if _, err := config.Load(cfgPath); err != nil {
		w.println(w.yellow(fmt.Sprintf("  ! Config saved, but validation reported: %v", err)))
	} else {
		w.println(w.green("  ✓ Config validated successfully!"))
	}
	return nil
}

func (w *Wizard) renderNextSteps(cfgPath string, cfg *config.Config) {
	absCfg := cfgPath
	if abs, err := filepath.Abs(cfgPath); err == nil {
		absCfg = abs
	}

	w.println("")
	w.println(w.bold("══════════════════════════════════════════════════════════════"))
	w.println(w.bold("  How to Use NanoGate (Quick Tutorial)"))
	w.println(w.bold("══════════════════════════════════════════════════════════════"))
	w.println("")
	w.println(w.cyan("1. Test your gateway in the terminal:"))
	w.println(fmt.Sprintf("     nanogate -config %s", cfgPath))
	w.println(w.dim("   (Press Ctrl+C to stop after verifying servers are ready.)"))
	w.println("")

	if cfg.Gateway.Protocol == "http" {
		listen := cfg.Gateway.Listen
		if listen == "" {
			listen = ":8080"
		}
		if strings.HasPrefix(listen, ":") {
			listen = "http://localhost" + listen
		} else if !strings.HasPrefix(listen, "http") {
			listen = "http://" + listen
		}
		w.println(w.cyan("2. Connect your HTTP/SSE MCP client:"))
		w.println(fmt.Sprintf("     Streamable HTTP: %s/mcp", listen))
		w.println(fmt.Sprintf("     Legacy SSE:      %s/sse", listen))
		w.println(fmt.Sprintf("     Health check:    %s/health", listen))
		if cfg.Gateway.AuthToken != "" {
			w.println("     Header:          Authorization: Bearer <GATEWAY_TOKEN from .env>")
		}
	} else {
		snippet := struct {
			MCPServers map[string]struct {
				Command string   `json:"command"`
				Args    []string `json:"args"`
			} `json:"mcpServers"`
		}{
			MCPServers: map[string]struct {
				Command string   `json:"command"`
				Args    []string `json:"args"`
			}{
				"nanogate": {
					Command: w.executable,
					Args:    []string{"-config", absCfg},
				},
			},
		}
		raw, _ := json.MarshalIndent(snippet, "   ", "  ")
		w.println(w.cyan("2. Paste this into Claude Desktop / Cursor MCP config:"))
		w.println("   " + string(raw))
	}

	w.println("")
	w.println(w.cyan("3. Useful commands:"))
	w.println("     nanogate wizard   — open this setup & tutorial anytime")
	w.println("     nanogate update   — update NanoGate to the latest GitHub release")
	w.println("     nanogate -version — check your installed version")
	w.println("")
}

func (w *Wizard) runTutorial(ctx context.Context) error {
	pages := []struct {
		title string
		lines []string
	}{
		{
			title: "1/4 • How NanoGate Saves RAM",
			lines: []string{
				"Normally, every MCP server stays running in RAM for the whole session.",
				"NanoGate sits in the middle and keeps your memory footprint tiny:",
				"",
				"  [LLM Client] ──(1 connection)──▶ [NanoGate]",
				"                                      ├─ tools/list  ──▶ served from cache (0 MB spawned)",
				"                                      ├─ tools/call  ──▶ spawns server on demand",
				"                                      └─ idle (300s) ──▶ stops server, reclaims RAM",
				"",
				"• Lazy loading is ON by default for all stdio servers.",
				"• Crashing child servers are isolated and respawned on the next call.",
			},
		},
		{
			title: "2/4 • Connecting Your AI Client",
			lines: []string{
				"Instead of adding 10 servers inside Claude Desktop or Cursor,",
				"register ONLY NanoGate:",
				"",
				`  {`,
				`    "mcpServers": {`,
				`      "nanogate": {`,
				fmt.Sprintf(`        "command": %q,`, w.executable),
				`        "args": ["-config", "/path/to/nanogate.yaml"]`,
				`      }`,
				`    }`,
				`  }`,
				"",
				"Need remote access? Set `gateway.protocol: http` in nanogate.yaml",
				"to expose Streamable HTTP (/mcp) and SSE (/sse) with Bearer auth.",
			},
		},
		{
			title: "3/4 • Secrets, .env & Built-in Tools",
			lines: []string{
				"Never hardcode API keys in nanogate.yaml. Use ${VAR_NAME} instead:",
				"",
				"  env:",
				"    GITHUB_PERSONAL_ACCESS_TOKEN: \"${GITHUB_PERSONAL_ACCESS_TOKEN}\"",
				"",
				"NanoGate automatically loads .env from:",
				"  1. Beside your nanogate.yaml",
				"  2. Current working directory (.env)",
				"  3. ~/.nanogate/.env",
				"",
				"Your AI agent can also use the built-in `nanogate_set_env` tool",
				"to save secrets without ever reading your .env file!",
			},
		},
		{
			title: "4/4 • Essential Commands Cheat Sheet",
			lines: []string{
				"  nanogate                      Run gateway (uses ./nanogate.yaml)",
				"  nanogate -config my.yaml      Run with a specific config file",
				"  nanogate -verbose             Show detailed logs on stderr",
				"  nanogate wizard               Open this interactive setup & tutorial",
				"  nanogate update               Self-update from GitHub Releases",
				"  nanogate update -check        Check if a newer version is available",
				"  nanogate -version             Print current version",
				"",
				"Docs: https://nanogate.fiandev.com",
			},
		},
	}

	for i, p := range pages {
		if err := ctx.Err(); err != nil {
			return err
		}
		w.println("")
		w.println(w.cyan("┌─ " + p.title + " " + strings.Repeat("─", max(0, 56-len(p.title)))))
		for _, line := range p.lines {
			w.println(w.cyan("│ ") + line)
		}
		w.println(w.cyan("└" + strings.Repeat("─", 59)))

		label := "Press Enter for next page (or 'q' for menu)"
		if i == len(pages)-1 {
			label = "Press Enter to return to menu"
		}
		resp, err := w.prompt(label, "")
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		if strings.EqualFold(strings.TrimSpace(resp), "q") {
			return nil
		}
	}
	return nil
}

func (w *Wizard) stepBanner(step, total int, title string) {
	w.println(w.bold(fmt.Sprintf("[Step %d/%d] %s", step, total, title)))
	w.println(w.dim(strings.Repeat("─", 50)))
}

func (w *Wizard) prompt(label, def string) (string, error) {
	if def != "" {
		fmt.Fprintf(w.out, "%s %s: ", label, w.dim("["+def+"]"))
	} else {
		fmt.Fprintf(w.out, "%s: ", label)
	}
	line, err := w.in.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	val := strings.TrimSpace(line)
	if val == "" {
		val = def
	}
	if errors.Is(err, io.EOF) && line == "" {
		return val, io.EOF
	}
	return val, nil
}

func (w *Wizard) promptBool(label string, def bool) (bool, error) {
	hint := "y/N"
	defStr := "n"
	if def {
		hint = "Y/n"
		defStr = "y"
	}
	ans, err := w.prompt(fmt.Sprintf("%s (%s)", label, hint), defStr)
	if err != nil && !errors.Is(err, io.EOF) {
		return def, err
	}
	switch strings.ToLower(strings.TrimSpace(ans)) {
	case "y", "yes", "true", "1":
		return true, nil
	case "n", "no", "false", "0":
		return false, nil
	default:
		return def, nil
	}
}

func (w *Wizard) println(s string) {
	fmt.Fprintln(w.out, s)
}

func (w *Wizard) bold(s string) string {
	if !w.color {
		return s
	}
	return "\033[1m" + s + "\033[0m"
}

func (w *Wizard) dim(s string) string {
	if !w.color {
		return s
	}
	return "\033[2m" + s + "\033[0m"
}

func (w *Wizard) cyan(s string) string {
	if !w.color {
		return s
	}
	return "\033[36m" + s + "\033[0m"
}

func (w *Wizard) green(s string) string {
	if !w.color {
		return s
	}
	return "\033[32m" + s + "\033[0m"
}

func (w *Wizard) yellow(s string) string {
	if !w.color {
		return s
	}
	return "\033[33m" + s + "\033[0m"
}

func randomHexToken(numBytes int) (string, error) {
	b := make([]byte, numBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate token: %w", err)
	}
	return hex.EncodeToString(b), nil
}
