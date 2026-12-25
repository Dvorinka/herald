package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/Dvorinka/herald/integrations/terraform-provider-herald/internal/provider"
	"github.com/Dvorinka/herald/integrations/terraform-provider-herald/internal/tfplugin6"
)

func main() {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := provider.New()
	p.SetCancel(cancel)
	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
		select {
		case <-sig:
			cancel()
		case <-ctx.Done():
		}
	}()
	if err := tfplugin6.Serve(ctx, p); err != nil {
		fmt.Fprintln(os.Stderr, "herald provider:", err)
		os.Exit(1)
	}
}
