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
	"text/tabwriter"
	"time"

	"github.com/fiandev/nanogate/internal/cli"
	"github.com/fiandev/nanogate/internal/config"
	"github.com/fiandev/nanogate/internal/gateway"
	"github.com/fiandev/nanogate/internal/observability"
	"github.com/fiandev/nanogate/internal/updater"
	"github.com/fiandev/nanogate/internal/wizard"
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
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "wizard":
			os.Exit(runWizard(os.Args[2:]))
		case "update":
			os.Exit(runUpdate(os.Args[2:]))
		case "tools":
			os.Exit(runTools(os.Args[2:]))
		case "version":
			fmt.Printf("nanogate %s\n", resolveVersion())
			return
		}
	}

	cfgFlag := flag.String("config", "", "path to gateway config (default: ./nanogate.yaml, then configs/default.yaml)")
	isVerbose := flag.Bool("verbose", false, "toggle verbose mode (true/false)")
	quiet := flag.Bool("quiet", false, "suppress startup UI banner")
	noReload := flag.Bool("no-reload", false, "disable hot-reload of config changes")
	reloadInterval := flag.Duration("reload-interval", 500*time.Millisecond, "interval between config file checks (e.g. 500ms)")
	reloadDebounce := flag.Duration("reload-debounce", 150*time.Millisecond, "debounce window for config reload events (e.g. 150ms)")
	showVersion := flag.Bool("version", false, "print version and exit")

	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: nanogate [command] [flags]\n\n")
		fmt.Fprintf(os.Stderr, "Commands:\n")
		fmt.Fprintf(os.Stderr, "  tools     manage cached MCP tool state (e.g. tools refresh)\n")
		fmt.Fprintf(os.Stderr, "  wizard    interactive setup & tutorial TUI\n")
		fmt.Fprintf(os.Stderr, "  update    check for and install the latest release from GitHub\n")
		fmt.Fprintf(os.Stderr, "  version   print version and exit\n\n")
		fmt.Fprintf(os.Stderr, "Gateway flags:\n")
		flag.PrintDefaults()
	}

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

	for _, envPath := range config.EnvPaths(cfgPath) {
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
		gw, err = gateway.NewWithOptions(cfg, logger.Logger, gateway.WithConfigPath(cfgPath))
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
					Cached:    s.Cached,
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

func runWizard(args []string) int {
	fs := flag.NewFlagSet("wizard", flag.ContinueOnError)
	cfgFlag := fs.String("config", "nanogate.yaml", "path to config file to create or update")
	noColor := fs.Bool("no-color", false, "disable ANSI colors")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: nanogate wizard [flags]\n\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	w := wizard.New(wizard.Options{
		In:         os.Stdin,
		Out:        os.Stdout,
		ConfigPath: *cfgFlag,
		Version:    resolveVersion(),
		NoColor:    *noColor,
	})
	if err := w.Run(ctx); err != nil && err != context.Canceled {
		fmt.Fprintln(os.Stderr, "wizard error:", err)
		return 1
	}
	return 0
}

func runUpdate(args []string) int {
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	checkOnly := fs.Bool("check", false, "check if an update is available without installing")
	targetVer := fs.String("version", "latest", "target release version (e.g. 0.2.0 or latest)")
	force := fs.Bool("force", false, "reinstall even if already on the target version")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: nanogate update [flags]\n\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	curVer := resolveVersion()
	u := updater.New()
	u.UserAgent = "nanogate/" + curVer

	fmt.Printf("Checking GitHub releases for %s (current: %s)...\n", updater.DefaultRepo, curVer)
	res, err := u.Update(ctx, updater.Options{
		CurrentVersion: curVer,
		TargetVersion:  *targetVer,
		CheckOnly:      *checkOnly,
		Force:          *force,
		Out:            os.Stdout,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "update error:", err)
		return 1
	}

	if *checkOnly {
		if res.UpToDate {
			fmt.Printf("nanogate is up to date (%s).\n", res.LatestVersion)
		} else {
			fmt.Printf("Update available: %s -> %s (%s)\n", res.CurrentVersion, res.LatestVersion, res.ReleaseURL)
			fmt.Println("Run `nanogate update` to install.")
		}
		return 0
	}

	if !res.Updated {
		fmt.Printf("nanogate is already up to date (%s).\n", res.LatestVersion)
		return 0
	}

	fmt.Printf("Updated nanogate %s -> %s (%s)\n", res.CurrentVersion, res.LatestVersion, res.ExecutablePath)
	return 0
}

func runTools(args []string) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprintf(os.Stderr, "Usage: nanogate tools <subcommand> [flags]\n\n")
		fmt.Fprintf(os.Stderr, "Subcommands:\n")
		fmt.Fprintf(os.Stderr, "  refresh   fetch tools from configured MCP servers, save state, and kill subprocesses immediately\n")
		if len(args) == 0 {
			return 2
		}
		return 0
	}
	switch args[0] {
	case "refresh":
		return runToolsRefresh(args[1:])
	default:
		fmt.Fprintf(os.Stderr, "unknown tools subcommand %q (expected: refresh)\n", args[0])
		return 2
	}
}

func runToolsRefresh(args []string) int {
	fs := flag.NewFlagSet("tools refresh", flag.ContinueOnError)
	cfgFlag := fs.String("config", "", "path to gateway config (default: ./nanogate.yaml, then configs/default.yaml)")
	stateFlag := fs.String("state", "", "path to tools state file (default: <config-dir>/.nanogate-tools.json)")
	serverFlag := fs.String("server", "", "refresh only the named MCP server")
	timeoutFlag := fs.Duration("timeout", 30*time.Second, "per-server probe timeout")
	concurrencyFlag := fs.Int("concurrency", 8, "max parallel goroutines for refreshing MCP servers")
	verboseFlag := fs.Bool("verbose", false, "print step-by-step logs to stderr")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: nanogate tools refresh [flags]\n\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}

	cfgPath := resolveConfigPath(*cfgFlag)
	for _, envPath := range config.EnvPaths(cfgPath) {
		if err := config.LoadDotEnv(envPath); err != nil {
			fmt.Fprintln(os.Stderr, "env file error:", err)
			return 1
		}
	}

	cfg, err := config.Load(cfgPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "config error:", err)
		return 1
	}

	logger, cleanup := observability.NewConfigurableLogger("warn")
	defer cleanup()
	logger.SetQuiet(!*verboseFlag)
	logger.Info("using config", "path", cfgPath)

	opts := []gateway.Option{gateway.WithConfigPath(cfgPath)}
	if *stateFlag != "" {
		opts = append(opts, gateway.WithToolsStatePath(*stateFlag))
	}

	gw, err := gateway.NewWithOptions(cfg, logger.Logger, opts...)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gateway init error:", err)
		return 1
	}
	defer func() { _ = gw.Manager().Close() }()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	statuses, refreshErr := gw.RefreshTools(ctx, gateway.RefreshOptions{
		Server:      *serverFlag,
		Timeout:     *timeoutFlag,
		Concurrency: *concurrencyFlag,
	})
	if len(statuses) == 0 && refreshErr != nil {
		fmt.Fprintln(os.Stderr, "tools refresh error:", refreshErr)
		return 1
	}

	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "SERVER\tPROTOCOL\tSTATUS\tTOOLS\tRESOURCES\tPROMPTS")
	for _, s := range statuses {
		status := "ok"
		if !s.Ready {
			if s.Err != nil {
				status = "error: " + s.Err.Error()
			} else {
				status = "failed"
			}
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%d\t%d\n",
			s.Name, s.Protocol, status, s.Tools, s.Resources, s.Prompts)
	}
	_ = tw.Flush()
	fmt.Printf("\nTools state saved to %s\n", gw.ToolsStatePath())

	if refreshErr != nil {
		fmt.Fprintln(os.Stderr, "tools refresh completed with errors:", refreshErr)
	}
	return 0
}
