// Package kv synchronizes Vault KV v1 and KV v2 prefixes from a source
// Vault to one or more target Vaults.
package kv

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/hashicorp/vault/api"

	"github.com/the-maldridge/vsync/config"
)

// Client pairs a Vault API client with a short label used in logs.
type Client struct {
	client *api.Client
	label  string
}

// NewVaultClient wraps an authenticated Vault API client with a label
// used in log messages.
func NewVaultClient(client *api.Client, label string) *Client {
	return &Client{client: client, label: label}
}

// API returns the underlying Vault API client.
func (v *Client) API() *api.Client { return v.client }

// Label returns the log label for this Vault.
func (v *Client) Label() string { return v.label }

// kvClient abstracts KV v1 and v2 Get/Put operations.
type kvClient interface {
	get(ctx context.Context, path string) (map[string]interface{}, error)
	put(ctx context.Context, path string, data map[string]interface{}) error
}

// v1kv adapts *api.KVv1 to kvClient.
type v1kv struct {
	kv *api.KVv1
}

func (k *v1kv) get(ctx context.Context, path string) (map[string]interface{}, error) {
	secret, err := k.kv.Get(ctx, path)
	if err != nil {
		return nil, err
	}
	if secret == nil {
		return nil, nil
	}
	return secret.Data, nil
}

func (k *v1kv) put(ctx context.Context, path string, data map[string]interface{}) error {
	return k.kv.Put(ctx, path, data)
}

// v2kv adapts *api.KVv2 to kvClient.
type v2kv struct {
	kv *api.KVv2
}

func (k *v2kv) get(ctx context.Context, path string) (map[string]interface{}, error) {
	secret, err := k.kv.Get(ctx, path)
	if err != nil {
		return nil, err
	}
	if secret == nil {
		return nil, nil
	}
	return secret.Data, nil
}

func (k *v2kv) put(ctx context.Context, path string, data map[string]interface{}) error {
	_, err := k.kv.Put(ctx, path, data)
	return err
}

// kvFor returns a kvClient for the given mount and KV version, erroring
// on any version other than 1 or 2.
func kvFor(client *api.Client, mount string, version int) (kvClient, error) {
	switch version {
	case 1:
		return &v1kv{kv: client.KVv1(mount)}, nil
	case 2:
		return &v2kv{kv: client.KVv2(mount)}, nil
	default:
		return nil, fmt.Errorf("unsupported KV version %d", version)
	}
}

// NormalizePath trims leading and trailing slashes from a path.
func NormalizePath(p string) string {
	return strings.Trim(p, "/")
}

// JoinPath joins non-empty path segments with single slashes.
func JoinPath(segments ...string) string {
	out := make([]string, 0, len(segments))
	for _, s := range segments {
		if s = strings.Trim(s, "/"); s != "" {
			out = append(out, s)
		}
	}
	return strings.Join(out, "/")
}

// listPath returns the Vault API list path for a prefix within a mount.
// KV v2 lists live under the metadata/ subtree.
func listPath(mount, prefix string, kvVersion int) string {
	if kvVersion == 2 {
		return JoinPath(mount, "metadata", prefix)
	}
	return JoinPath(mount, prefix)
}

// leafPath returns the mount-relative secret path for a leaf key within
// a prefix.
func leafPath(prefix, leaf string) string {
	return JoinPath(prefix, leaf)
}

// parseListResult splits a Vault list response into leaf secret names
// and subdirectory names. Vault returns both in Data["keys"]; entries
// with a trailing slash are subdirectories (returned here without the
// slash). Nil data and non-string elements are safely ignored.
func parseListResult(secret *api.Secret) (leaves []string, subdirs []string) {
	if secret == nil || secret.Data == nil {
		return nil, nil
	}
	for _, k := range toStringSlice(secret.Data["keys"]) {
		if strings.HasSuffix(k, "/") {
			if dir := strings.Trim(k, "/"); dir != "" {
				subdirs = append(subdirs, dir)
			}
			continue
		}
		leaves = append(leaves, k)
	}
	return leaves, subdirs
}

func toStringSlice(v interface{}) []string {
	list, ok := v.([]interface{})
	if !ok {
		return nil
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// isNotFound reports whether err is a Vault 404 response.
func isNotFound(err error) bool {
	var re *api.ResponseError
	return errors.As(err, &re) && re.StatusCode == 404
}

// SyncAll syncs every configured prefix from the source to all targets.
// Per-prefix failures are aggregated and returned via errors.Join.
func SyncAll(ctx context.Context, logger *slog.Logger, source *Client, targets []*Client, prefixes []config.PrefixConfig) error {
	var errs []error
	for _, prefix := range prefixes {
		if err := SyncPrefix(ctx, logger, source, targets, prefix); err != nil {
			errs = append(errs, fmt.Errorf("prefix %q: %w", prefix.Path, err))
		}
	}
	return errors.Join(errs...)
}

// SyncPrefix syncs a single KV prefix from the source Vault to all
// targets. The prefix is enumerated recursively on the source; each
// leaf secret is written to every target. Per-leaf and per-target
// errors are collected and returned joined.
func SyncPrefix(ctx context.Context, logger *slog.Logger, source *Client, targets []*Client, prefix config.PrefixConfig) error {
	mount := prefix.SourceMount
	if mount == "" {
		mount = "secret"
	}
	srcKV, err := kvFor(source.client, mount, prefix.KVVersion)
	if err != nil {
		return err
	}

	// Pre-build target KV clients so configuration errors surface early.
	type targetKV struct {
		label string
		kv    kvClient
	}
	targetsKV := make([]targetKV, 0, len(targets))
	for _, t := range targets {
		targetMount := prefix.TargetMount
		if targetMount == "" {
			targetMount = "secret"
		}
		tkv, err := kvFor(t.client, targetMount, prefix.KVVersion)
		if err != nil {
			return fmt.Errorf("target %q: %w", t.label, err)
		}
		targetsKV = append(targetsKV, targetKV{label: t.label, kv: tkv})
	}

	root := NormalizePath(prefix.Path)
	listRoot := listPath(mount, root, prefix.KVVersion)

	synced := 0
	var errs []error

	var walk func(sub string)
	walk = func(sub string) {
		if ctx.Err() != nil {
			return
		}
		absList := JoinPath(listRoot, sub)
		secret, err := source.client.Logical().ListWithContext(ctx, absList)
		if err != nil {
			if isNotFound(err) {
				logger.Debug("listing prefix", "vault", source.label, "list_path", absList, "error", "not found; treating as empty")
				return
			}
			errs = append(errs, fmt.Errorf("list %q on source %q: %w", absList, source.label, err))
			return
		}

		leaves, subdirs := parseListResult(secret)
		for _, leaf := range leaves {
			if ctx.Err() != nil {
				return
			}
			secretPath := leafPath(root, JoinPath(sub, leaf))
			data, err := srcKV.get(ctx, secretPath)
			if errors.Is(err, api.ErrSecretNotFound) || (err == nil && data == nil) {
				// Listed but unreadable, e.g. a KV v2 secret whose
				// latest version is deleted. Nothing to copy.
				logger.Debug("skipping secret with no data", "vault", source.label, "path", secretPath)
				continue
			}
			if err != nil {
				errs = append(errs, fmt.Errorf("get %q on source %q: %w", secretPath, source.label, err))
				continue
			}
			ok := true
			for _, t := range targetsKV {
				if err := t.kv.put(ctx, secretPath, data); err != nil {
					ok = false
					errs = append(errs, fmt.Errorf("put %q on target %q: %w", secretPath, t.label, err))
				}
			}
			if ok {
				synced++
			}
		}
		for _, dir := range subdirs {
			walk(JoinPath(sub, dir))
		}
	}

	walk("")

	logger.Info("prefix sync complete",
		"prefix", prefix.Path,
		"kv_version", prefix.KVVersion,
		"source", source.label,
		"keys_synced", synced,
		"errors", len(errs),
	)
	return errors.Join(errs...)
}
