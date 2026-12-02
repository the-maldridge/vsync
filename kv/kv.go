// Package kv synchronizes Vault KV v1 and KV v2 prefixes from a source
// Vault to one or more target Vaults.
package kv

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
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
	// remove permanently deletes a secret. For KV v2 this removes the
	// metadata and every version, so the key disappears from listings.
	remove(ctx context.Context, path string) error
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

func (k *v1kv) remove(ctx context.Context, path string) error {
	return k.kv.Delete(ctx, path)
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

func (k *v2kv) remove(ctx context.Context, path string) error {
	return k.kv.DeleteMetadata(ctx, path)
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

// unchanged reports whether the secret at path on the target already
// holds exactly data. A missing secret is not an error, just a change.
func unchanged(ctx context.Context, kv kvClient, path string, data map[string]interface{}) (bool, error) {
	have, err := kv.get(ctx, path)
	if errors.Is(err, api.ErrSecretNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return have != nil && reflect.DeepEqual(have, data), nil
}

// targetKV is a target Vault with its KV mount and version-specific client.
type targetKV struct {
	client *Client
	mount  string
	kv     kvClient
}

// listLeaves recursively lists every secret path (relative to the mount)
// under root. A 404 on a directory is treated as empty. Listing errors
// are joined and returned alongside whatever was found, so callers must
// not treat the result as complete when err is non-nil.
func listLeaves(ctx context.Context, logger *slog.Logger, c *Client, mount, root string, kvVersion int) ([]string, error) {
	listRoot := listPath(mount, root, kvVersion)
	var leaves []string
	var errs []error

	var walk func(sub string)
	walk = func(sub string) {
		if ctx.Err() != nil {
			errs = append(errs, ctx.Err())
			return
		}
		absList := JoinPath(listRoot, sub)
		secret, err := c.client.Logical().ListWithContext(ctx, absList)
		if err != nil {
			if isNotFound(err) {
				logger.Debug("listing prefix", "vault", c.label, "list_path", absList, "error", "not found; treating as empty")
				return
			}
			errs = append(errs, fmt.Errorf("list %q on %q: %w", absList, c.label, err))
			return
		}
		names, subdirs := parseListResult(secret)
		for _, n := range names {
			leaves = append(leaves, leafPath(root, JoinPath(sub, n)))
		}
		for _, dir := range subdirs {
			walk(JoinPath(sub, dir))
		}
	}
	walk("")
	return leaves, errors.Join(errs...)
}

// SyncPrefix syncs a single KV prefix from the source Vault to all
// targets. The prefix is enumerated recursively on the source; each
// leaf secret is written to every target. If prefix.Prune is set,
// secrets under the prefix on a target that are absent from the source
// are then deleted from that target. Per-leaf and per-target errors are
// collected and returned joined.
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
		targetsKV = append(targetsKV, targetKV{client: t, mount: targetMount, kv: tkv})
	}

	root := NormalizePath(prefix.Path)
	var errs []error

	srcLeaves, listErr := listLeaves(ctx, logger, source, mount, root, prefix.KVVersion)
	if listErr != nil {
		errs = append(errs, listErr)
	}

	synced, writes, skipped := 0, 0, 0
	readWarned := map[string]bool{}
	for _, secretPath := range srcLeaves {
		if ctx.Err() != nil {
			break
		}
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
			if !prefix.AlwaysWrite {
				same, err := unchanged(ctx, t.kv, secretPath, data)
				if err != nil {
					// Cannot read the target (e.g. no read permission):
					// fall back to writing, and say so once per target.
					if !readWarned[t.client.label] {
						readWarned[t.client.label] = true
						logger.Warn("cannot read target to compare; writing without comparing",
							"target", t.client.label, "path", secretPath, "error", err)
					}
				} else if same {
					skipped++
					continue
				}
			}
			if err := t.kv.put(ctx, secretPath, data); err != nil {
				ok = false
				errs = append(errs, fmt.Errorf("put %q on target %q: %w", secretPath, t.client.label, err))
				continue
			}
			writes++
		}
		if ok {
			synced++
		}
	}

	pruned := 0
	if prefix.Prune {
		n, err := prunePrefix(ctx, logger, prefix, root, srcLeaves, listErr, targetsKV)
		pruned = n
		if err != nil {
			errs = append(errs, err)
		}
	}

	logger.Info("prefix sync complete",
		"prefix", prefix.Path,
		"kv_version", prefix.KVVersion,
		"source", source.label,
		"keys_synced", synced,
		"writes", writes,
		"skipped_unchanged", skipped,
		"keys_pruned", pruned,
		"errors", len(errs),
	)
	return errors.Join(errs...)
}

// prunePrefix deletes, on each target, every secret under root that is
// not in srcLeaves. It refuses to prune at all when the source listing
// was incomplete or empty, since either would turn a source-side
// problem into mass deletion on every target. A target whose own
// listing is incomplete is skipped for the same reason.
func prunePrefix(ctx context.Context, logger *slog.Logger, prefix config.PrefixConfig, root string, srcLeaves []string, srcListErr error, targets []targetKV) (int, error) {
	if srcListErr != nil {
		logger.Warn("prune skipped: source listing was incomplete", "prefix", prefix.Path)
		return 0, nil
	}
	if len(srcLeaves) == 0 {
		logger.Warn("prune skipped: source prefix has no secrets; refusing to empty the targets", "prefix", prefix.Path)
		return 0, nil
	}
	want := make(map[string]struct{}, len(srcLeaves))
	for _, p := range srcLeaves {
		want[p] = struct{}{}
	}

	pruned := 0
	var errs []error
	for _, t := range targets {
		label := t.client.label
		have, err := listLeaves(ctx, logger, t.client, t.mount, root, prefix.KVVersion)
		if err != nil {
			logger.Warn("prune skipped for target: its listing was incomplete", "prefix", prefix.Path, "target", label)
			errs = append(errs, fmt.Errorf("prune on target %q: %w", label, err))
			continue
		}
		for _, p := range have {
			if ctx.Err() != nil {
				return pruned, errors.Join(append(errs, ctx.Err())...)
			}
			if _, keep := want[p]; keep {
				continue
			}
			if err := t.kv.remove(ctx, p); err != nil {
				errs = append(errs, fmt.Errorf("delete %q on target %q: %w", p, label, err))
				continue
			}
			logger.Info("pruned secret absent from source", "target", label, "path", p)
			pruned++
		}
	}
	return pruned, errors.Join(errs...)
}
