# vsync

One-to-many, one-way synchronization of HashiCorp Vault KV v1 and v2
prefixes from a single source Vault to one or more target Vaults.

Authentication is Vault TLS certificate auth (`cert` auth method) only.

## Build

    make build

builds a static binary (`CGO_ENABLED=0`, `-trimpath`) with the version,
commit and commit date stamped in. `make build VERSION=v1.2.3` overrides
the version, which otherwise comes from `git describe`. A plain
`go build -o vsync .` also works; it reports version `dev` and takes the
commit from the build's embedded VCS information.

    $ ./vsync -V
    vsync v1.2.3 (commit 0123456789ab, 2026-01-02T03:04:05Z, go1.26.2 linux/amd64)

`-dirty` is appended to the commit when the tree had uncommitted
changes. The date is the commit time, not the wall-clock build time, so
rebuilding the same commit gives the same binary.

## Configure

Copy `config.example.yaml` to `config.yaml` and edit it. Each of the
source and every target needs an `address`, a client certificate and key
(`tls.client_cert_file`, `tls.client_key_file`), and optionally a cert
auth mount path and role. Each entry in `prefixes` names a path, the KV
version (1 or 2), the source and target mounts (default `secret`), and
optionally `sync_interval`, `always_write` and `prune` (see below).

`sync_interval` (default `5m`, minimum `1s`), `log_level` (`debug`, `info`, `warn`,
`error`) and `log_format` (`text`, `json`) are optional.

## Run

    ./vsync -c config.yaml

Syncs every prefix immediately, then repeats each prefix on its own
interval until it receives SIGINT or SIGTERM. Sync failures are logged
and do not stop the daemon.

### Per-prefix intervals

The top-level `sync_interval` is the default for every prefix. A prefix
can override it:

    sync_interval: 10m
    prefixes:
      - path: exports/app-a
        kv_version: 2
        sync_interval: 30s      # this prefix every 30s
      - path: legacy/creds
        kv_version: 1           # inherits 10m

Prefixes due at the same moment are synced together; passes never
overlap, so a slow prefix delays the others rather than running in
parallel with them. If a pass overruns an interval, the missed runs are
skipped, not queued. Tokens are refreshed at the start of each pass that
has something due.

    ./vsync -c config.yaml -once

Runs a single sync pass over every prefix, ignoring intervals, and exits: status 0 if everything synced, 1 if
startup or any prefix or target failed. Use this from cron or a systemd
timer.

## Behavior notes

- Prefixes are walked recursively on the source; every secret is copied
  to every target, except that secrets already identical on a target are
  not rewritten (see below).
- Every pass logs in again with the client certificate before syncing,
  so expiring Vault tokens do not stall the daemon. If a target's login
  fails, that target is skipped for the pass and the error is reported.
- By default, secrets deleted on the source are **not** deleted from the
  targets. Set `prune: true` on a prefix to change that.

## Unchanged secrets

Before writing, vsync reads the secret on the target and skips the write
if the data is already identical. This matters on KV v2, where every
write creates a new version (and replicates), so without it a daily sync
adds a version to every secret on every target for no change. A secret
that is changed on the source, differs on the target (including a
removed or extra key), or is missing from the target is written. The
comparison is on the data only, and works for KV v1 and v2.

This needs permission to read the secret on the target. If a read
fails, vsync logs one warning per target per pass and writes without
comparing, so a target token that can only write still works, with the
old rewrite-everything behavior.

To force every secret to be rewritten on every pass, set
`always_write: true` on the prefix:

    prefixes:
      - path: exports/app-a
        kv_version: 2
        always_write: true

The per-prefix summary log line reports `writes` (secrets written, per
target) and `skipped_unchanged` (per target) alongside `keys_synced`,
which counts a secret as synced whether it was written or already
matched.

## Pruning

With `prune: true` on a prefix, after copying, vsync lists that prefix
on each target and deletes every secret that is not on the source, so
the target ends up an exact mirror of the source under that prefix.

    prefixes:
      - path: exports/app-a
        kv_version: 2
        prune: true

Things to know before enabling it:

- **Deletion is permanent.** On KV v2 it removes the secret's metadata
  and all of its versions, not just the latest version. On KV v1 it
  deletes the secret. Anything written directly to a target under a
  pruned prefix is deleted on the next pass, so give each target prefix
  a single writer: vsync.
- **Scope is the prefix only.** Nothing outside `path` is touched, and
  `path` must not be empty or `/` when `prune` is set.
- **Safety stops.** Prune is skipped for a prefix, with a warning in the
  log, when the source listing had any error (a partial view would look
  like mass deletion) or when the source prefix contains no secrets at
  all (so a wrong path or an outage cannot empty the targets). If this
  stops you from clearing a prefix whose secrets were all deleted on the
  source, remove those secrets on the targets by hand. A target whose
  own listing fails is skipped and the error reported; other targets are
  still pruned.
- **Listed but unreadable secrets are kept.** A source secret that
  appears in the listing but cannot be read (for example a KV v2 secret
  whose latest version is deleted) still exists on the source, so it is
  neither copied nor pruned from targets.
- Each deletion is logged at info level, and the per-prefix summary line
  reports `keys_pruned`.
- Try it first on a non-production target: with debug logging and a
  copy of your config, run `./vsync -once` and read the `pruned secret`
  lines.
