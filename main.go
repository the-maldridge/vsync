// vsync is a one-to-many HashiCorp Vault KV v1/v2 prefix
// synchronization tool.
package main

import (
	"context"
	"flag"
	"fmt"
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
	flag.StringVar(&configPath, "c", "config.yaml", "path to the YAML configuration file")
	flag.StringVar(&configPath, "config", "config.yaml", "path to the YAML configuration file (alias of -c)")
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

	if err := kv.SyncAll(ctx, logger, sourceClient, targets, cfg.Prefixes); err != nil {
		logger.Error("initial sync failed", "error", err)
	}

	ticker := time.NewTicker(cfg.SyncInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			logger.Info("shutting down")
			return nil
		case <-ticker.C:
			if err := kv.SyncAll(ctx, logger, sourceClient, targets, cfg.Prefixes); err != nil {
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
