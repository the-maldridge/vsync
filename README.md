# vsync

One-to-many, one-way synchronization of HashiCorp Vault KV v1 and v2
prefixes from a single source Vault to one or more target Vaults.

Authentication is Vault TLS certificate auth (`cert` auth method) only.

## Build

    go build -o vsync .

## Configure

Copy `config.example.yaml` to `config.yaml` and edit it. Each of the
source and every target needs an `address`, a client certificate and key
(`tls.client_cert_file`, `tls.client_key_file`), and optionally a cert
auth mount path and role. Each entry in `prefixes` names a path, the KV
version (1 or 2) and the source and target mounts (default `secret`).

`sync_interval` (default `5m`), `log_level` (`debug`, `info`, `warn`,
`error`) and `log_format` (`text`, `json`) are optional.

## Run

    ./vsync -c config.yaml

Runs a sync immediately, then repeats every `sync_interval` until it
receives SIGINT or SIGTERM. Sync failures are logged and do not stop the
daemon.

    ./vsync -c config.yaml -once

Runs a single sync pass and exits: status 0 if everything synced, 1 if
startup or any prefix or target failed. Use this from cron or a systemd
timer.

## Behavior notes

- Prefixes are walked recursively on the source; every secret is written
  to every target.
- Every pass logs in again with the client certificate before syncing,
  so expiring Vault tokens do not stall the daemon. If a target's login
  fails, that target is skipped for the pass and the error is reported.
- Secrets deleted on the source are not deleted from the targets.
