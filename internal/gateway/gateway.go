// Package gateway wires config, registry, router, transports and optimizer together.
package gateway

import (
	"context"

	"github.com/fiandev/nanogate/internal/config"
)

type Gateway struct {
	cfg *config.Config
}

func New(cfg *config.Config) *Gateway { return &Gateway{cfg: cfg} }

// Run serves the northbound transport until ctx is cancelled.
// TODO: build registry, router, child manager, northbound server.
func (g *Gateway) Run(ctx context.Context) error {
	<-ctx.Done()
	return nil
}
