package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"tapit/internal/cli"
	"tapit/internal/release"
)

// Optional local release override supplied by -ldflags -X main.version=...
var version string

func main() {
	if version != "" {
		release.Version = version
	}
	// Desktop's CLI entry point must keep its inherited stdio and signal
	// disposition until the original bundled executable takes over.
	if handled, err := desktopCLI(); handled {
		if err != nil {
			fmt.Fprintln(os.Stderr, "tapit:", err)
			os.Exit(1)
		}
		return
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := cli.Run(ctx, os.Args[1:], os.Stdout, os.Stderr, release.Version); err != nil {
		fmt.Fprintln(os.Stderr, "tapit:", err)
		os.Exit(1)
	}
}
