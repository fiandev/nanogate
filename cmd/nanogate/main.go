// Command nanogate launches the MCP Gateway.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/fiandev/nanogate/internal/config"
	"github.com/fiandev/nanogate/internal/gateway"
)

func main() {
	cfgPath := flag.String("config", "gateway-config.yaml", "path to gateway config")
	flag.Parse()

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "config error:", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	gw := gateway.New(cfg)
	if err := gw.Run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "gateway error:", err)
		os.Exit(1)
	}
}
