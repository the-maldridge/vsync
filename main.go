// vsync is a one-to-many HashiCorp Vault KV v1/v2 prefix
// synchronization tool.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/the-maldridge/vsync/auth"
	"github.com/the-maldridge/vsync/config"
	"github.com/the-maldridge/vsync/kv"
	"github.com/the-maldridge/vsync/logging"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "vsync: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	var configPath string
	var once bool
	flag.StringVar(&configPath, "c", "config.yaml", "path to the YAML configuration file")
	flag.StringVar(&configPath, "config", "config.yaml", "path to the YAML configuration file (alias of -c)")
	flag.BoolVar(&once, "once", false, "run a single sync pass and exit non-zero if it fails")
	flag.Parse()

	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}

	logger, err := logging.New(cfg.LogLevel, cfg.LogFormat)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	source, err := auth.Build(ctx, cfg.Source)
	if err != nil {
		return err
	}
	logger.Info("authenticated", "vault", label(cfg.Source))
	sourceClient := kv.NewVaultClient(source, label(cfg.Source))

	var targets []*kv.Client
	for _, t := range cfg.Targets {
		client, err := auth.Build(ctx, t)
		if err != nil {
			return err
		}
		logger.Info("authenticated", "vault", label(t))
		targets = append(targets, kv.NewVaultClient(client, label(t)))
	}

	syncOnce := func() error {
		return kv.SyncAll(ctx, logger, sourceClient, targets, cfg.Prefixes)
	}

	if once {
		if err := syncOnce(); err != nil {
			return fmt.Errorf("sync failed: %w", err)
		}
		return nil
	}
	return runLoop(ctx, logger, cfg.SyncInterval, syncOnce)
}

// runLoop runs fn immediately and then every interval until ctx is
// cancelled. Errors from fn are logged and do not stop the loop.
func runLoop(ctx context.Context, logger *slog.Logger, interval time.Duration, fn func() error) error {
	if err := fn(); err != nil {
		logger.Error("initial sync failed", "error", err)
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			logger.Info("shutting down")
			return nil
		case <-ticker.C:
			if err := fn(); err != nil {
				logger.Error("sync failed", "error", err)
			}
		}
	}
}

func label(v config.VaultConfig) string {
	if v.Name != "" {
		return v.Name
	}
	return v.Address
}
