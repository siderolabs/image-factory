// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

// Package main is the entrypoint of the image factory.
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"

	"github.com/siderolabs/go-debug"
	"go.uber.org/zap"
	"golang.org/x/sys/unix"

	"github.com/siderolabs/image-factory/cmd/image-factory/cmd"
	"github.com/siderolabs/image-factory/pkg/enterprise"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func runDebugServer(ctx context.Context) {
	const debugAddr = ":9981"

	debugLogFunc := func(msg string) {
		log.Print(msg)
	}

	if err := debug.ListenAndServe(ctx, debugAddr, debugLogFunc); err != nil {
		log.Fatalf("failed to start debug server: %s", err)
	}
}

func run() error {
	ctx, cancel := signal.NotifyContext(context.Background(), unix.SIGINT, unix.SIGTERM)
	defer cancel()

	go runDebugServer(ctx)

	return runWithContext(ctx)
}

func runWithContext(ctx context.Context) error {
	// A subcommand runs instead of the factory, not alongside it, so it is dispatched before the
	// server's own flags are parsed.
	if len(os.Args) > 1 {
		for _, cmd := range subcommands {
			if os.Args[1] == cmd.name {
				return cmd.run(os.Args[2:], os.Stdout)
			}
		}
	}

	if err := initFlags(os.Args[1:]); err != nil {
		return err
	}

	opts, err := initConfig(config)
	if err != nil {
		return fmt.Errorf("failed to initialize config: %w", err)
	}

	cfg := zap.NewProductionConfig()
	cfg.Level = zap.NewAtomicLevelAt(logLevel.Value())

	logger, err := cfg.Build()
	if err != nil {
		return fmt.Errorf("failed to initialize production logger: %w", err)
	}

	logger.Debug("starting factory", zap.String("level", logLevel.String()), zap.Bool("enterprise", enterprise.Enabled()))

	return cmd.RunFactory(ctx, logger, opts)
}
