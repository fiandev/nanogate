// Command nanogate launches the MCP Gateway.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"syscall"
	"time"

	"github.com/fiandev/nanogate/internal/cli"
	"github.com/fiandev/nanogate/internal/config"
	"github.com/fiandev/nanogate/internal/gateway"
	"github.com/fiandev/nanogate/internal/observability"
)

var version = "dev"

func resolveVersion() string {
	if version != "" && version != "dev" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return version
}

func main() {
	cfgFlag := flag.String("config", "", "path to gateway config (default: ./nanogate.yaml, then configs/default.yaml)")
	isVerbose := flag.Bool("verbose", false, "toggle verbose mode (true/false)")
	quiet := flag.Bool("quiet", false, "suppress startup UI banner")
	noReload := flag.Bool("no-reload", false, "disable hot-reload of config changes")
	reloadInterval := flag.Duration("reload-interval", 500*time.Millisecond, "interval between config file checks (e.g. 500ms)")
	reloadDebounce := flag.Duration("reload-debounce", 150*time.Millisecond, "debounce window for config reload events (e.g. 150ms)")
	showVersion := flag.Bool("version", false, "print version and exit")

	flag.Parse()
	if *showVersion {
		fmt.Printf("nanogate %s\n", resolveVersion())
		return
	}
	logger, cleanup := observability.NewConfigurableLogger("info")

	defer cleanup()

	logger.SetQuiet(!*isVerbose)

	cfgPath := resolveConfigPath(*cfgFlag)
	logger.Info("using config", "path", cfgPath)

	for _, envPath := range envPaths(cfgPath) {
		if err := config.LoadDotEnv(envPath); err != nil {
			fmt.Fprintln(os.Stderr, "env file error:", err)
			os.Exit(1)
		}
	}

	cfg, err := config.Load(cfgPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "config error:", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var gw *gateway.Gateway
	if *noReload {
		gw, err = gateway.New(cfg, logger.Logger)
	} else {
		gw, err = gateway.NewWithOptions(cfg, logger.Logger, gateway.WithConfigWatch(cfgPath, *reloadInterval, *reloadDebounce))
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "gateway init error:", err)
		os.Exit(1)
	}

	if !*quiet {
		gw.SetOnReady(func(statuses []gateway.ServerStatus) {
			cliStatuses := make([]cli.ServerStatus, len(statuses))
			for i, s := range statuses {
				cliStatuses[i] = cli.ServerStatus{
					Name:      s.Name,
					Protocol:  s.Protocol,
					Ready:     s.Ready,
					Tools:     s.Tools,
					Resources: s.Resources,
					Prompts:   s.Prompts,
					Err:       s.Err,
				}
			}
			cli.RenderStartup(os.Stderr, cli.StartupInfo{
				ConfigPath: cfgPath,
				Config:     cfg,
				Statuses:   cliStatuses,
			})
		})
	}

	if err := gw.Run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "gateway error:", err)
		os.Exit(1)
	}
}

const (
	localConfig   = "nanogate.yaml"
	defaultConfig = "configs/default.yaml"
)

// resolveConfigPath picks the config by priority:
// 1. --config flag
// 2. ./nanogate.yaml in the working directory
// 3. default config (cwd-relative, then next to the executable).
func resolveConfigPath(flagPath string) string {
	if flagPath != "" {
		return flagPath
	}
	if fileExists(localConfig) {
		return localConfig
	}
	if fileExists(defaultConfig) {
		return defaultConfig
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		for _, p := range []string{
			filepath.Join(dir, defaultConfig),
			filepath.Join(dir, "..", defaultConfig),
		} {
			if fileExists(p) {
				return p
			}
		}
	}
	return defaultConfig
}

func envPaths(cfgPath string) []string {
	candidates := []string{
		filepath.Join(filepath.Dir(cfgPath), ".env"),
		".env",
		config.DefaultEnvPath(),
	}
	seen := make(map[string]bool, len(candidates))
	out := make([]string, 0, len(candidates))
	for _, p := range candidates {
		if p == "" {
			continue
		}
		key := filepath.Clean(p)
		if abs, err := filepath.Abs(key); err == nil {
			key = abs
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, p)
	}
	return out
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}
