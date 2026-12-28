package cmd

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/powerx-plugin/cli/internal/home"
)

func runRuntime(args []string, legacy bool) error {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if legacy {
		return home.RunLegacy(ctx, args, os.Stdout, publisherLocale())
	}
	return home.Run(ctx, args, os.Stdout, publisherLocale())
}
