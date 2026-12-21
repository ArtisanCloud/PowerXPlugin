package cmd

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/powerx-plugin/cli/internal/home"
)

func runHome(args []string) error {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	return home.Run(ctx, args, os.Stdout, publisherLocale())
}
