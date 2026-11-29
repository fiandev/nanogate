// Command nanogate launches the MCP Gateway.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/fiandev/nanogate/internal/cli"
	"github.com/fiandev/nanogate/internal/config"
	"github.com/fiandev/nanogate/internal/gateway"
	"github.com/fiandev/nanogate/internal/observability"
)

func main() {
	cfgFlag := flag.String("config", "", "path to gateway config (default: ./nanogate.yaml, then configs/default.yaml)")
	isVerbose := flag.Bool("verbose", false, "toggle verbose mode (true/false)")
	quiet := flag.Bool("quiet", false, "suppress startup UI banner")

	flag.Parse()
	logger, cleanup := observability.NewConfigurableLogger("info")

	defer cleanup()

	logger.SetQuiet(!*isVerbose)

	cfgPath := resolveConfigPath(*cfgFlag)
	logger.Info("using config", "path", cfgPath)

	if envPath := config.DefaultEnvPath(); envPath != "" {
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

	gw, err := gateway.New(cfg, logger.Logger)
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

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}
