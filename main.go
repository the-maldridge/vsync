// vsync is a one-to-many HashiCorp Vault KV v1/v2 prefix
// synchronization tool.
package main

import (
	"context"
	"errors"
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
	logger.Info("authenticated", "vault", auth.Label(cfg.Source))
	sourceClient := kv.NewVaultClient(source, auth.Label(cfg.Source))

	type target struct {
		cfg    config.VaultConfig
		client *kv.Client
	}
	var targets []target
	for _, t := range cfg.Targets {
		client, err := auth.Build(ctx, t)
		if err != nil {
			return err
		}
		logger.Info("authenticated", "vault", auth.Label(t))
		targets = append(targets, target{cfg: t, client: kv.NewVaultClient(client, auth.Label(t))})
	}

	// Each pass logs in again first. The daemon is long-lived and cert
	// auth tokens expire, so a login at startup alone would leave every
	// later pass failing with permission denied. Passes that start
	// right after startup log in twice, which is harmless.
	syncOnce := func() error {
		if err := auth.Login(ctx, source, cfg.Source); err != nil {
			return fmt.Errorf("refresh source token: %w", err)
		}
		var errs []error
		live := make([]*kv.Client, 0, len(targets))
		for _, t := range targets {
			if err := auth.Login(ctx, t.client.API(), t.cfg); err != nil {
				// Skip this target for the pass; the others still sync.
				errs = append(errs, fmt.Errorf("refresh target token: %w", err))
				continue
			}
			live = append(live, t.client)
		}
		if err := kv.SyncAll(ctx, logger, sourceClient, live, cfg.Prefixes); err != nil {
			errs = append(errs, err)
		}
		return errors.Join(errs...)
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
