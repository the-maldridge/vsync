### Purpose (Why)

The purpose of this application is to provide one-to-many synchronization capabilities for HashiCorp Vault, allowing one
source Vault cluster to sync with multiple target Vault clusters. This will ensure that data across multiple clusters is
consistent and up-to-date.

### Change (What)

1. Authentication Mechanism: Authenticate to every Vault with the TLS certificate (`cert`) auth method. Other methods
(token, userpass, approle, etc.) are out of scope for now; the `auth` package is the place to add them.
2. Vault Package Usage: Use the official HashiCorp Vault Go packages (https://github.com/hashicorp/vault).
3. Synchronization Logic: Implement a unidirectional synchronization logic to sync KV v1 and v2 prefixes from the source
Vault to the target Vaults.
4. Configuration: Provide a configuration mechanism to specify the source Vault, target Vaults, and the prefixes to sync
using a YAML file.
5. Error Handling and Logging: Implement robust error handling and logging using Go's built-in `log/slog` package to
ensure the application can gracefully handle errors and provide useful logs for debugging.
6. Run Modes: Run as a daemon that syncs each prefix every `sync_interval` (default; overridable per prefix), or with `-once` as a single pass that exits
non-zero on failure, for cron or systemd timers.
7. Unchanged writes: A secret is not written to a target when the target already holds identical data, to avoid
creating a new KV v2 version on every pass. A per-prefix `always_write: true` disables this, and a target that
cannot be read falls back to writing.
8. Pruning: Deletions on the source are not propagated by default. A per-prefix `prune: true` option deletes secrets
under that prefix on each target that are absent from the source, with safety stops when the source listing is
incomplete or empty.
9. Non-goals: Nothing is synced from targets back to the source.

### Impact (So What)

• Data Consistency: Ensure that data across multiple Vault clusters is consistent and up-to-date.
• Scalability: Allow synchronization with multiple target Vault clusters.
• Flexibility: Support various authentication mechanisms and KV prefixes.
• Maintenance: Provide a clear and maintainable codebase with proper error handling and logging.

### Implementation Plan

1. Define the Application Structure
  • Create a new Go module with `go mod init github.com/the-maldridge/vsync`.
  • Define the main application package and its sub-packages (`auth`, `kv`, `config`, `logging`; the sync logic lives in `kv`).
2. Authentication Mechanism
  • Implement the `auth` package to handle different authentication mechanisms.
  • Use the official Vault Go packages to authenticate and obtain a client.
3. KV Synchronization Logic
  • Implement the `kv` package to handle the synchronization logic.
  • Implement functions to read data from the source Vault KV v1 and v2 prefixes.
  • Implement functions to write data to the target Vault KV v1 and v2 prefixes.
4. Configuration
  • Implement the `config` package to handle the configuration of source and target Vaults and prefixes.
  • Use a YAML configuration file to store the configuration settings.
  • Parse the YAML file using the `github.com/goccy/go-yaml` package.
5. Error Handling and Logging
  • Implement the `logging` package to handle error logging.
  • Use Go's built-in `log/slog` package for structured logging.
6. Main Application Logic
  • Implement the main application logic in the `main.go` file.
  • Parse the YAML configuration file and initialize the authentication client.
  • Call the KV synchronization logic to sync data from the source Vault to the target Vaults.
  • Implement a loop to continuously sync data at a specified interval (e.g., every 5 minutes), plus a `-once` mode.


### Critical Files

1. `main.go` - The main application logic.
2. `auth/auth.go` - Authentication logic.
3. `kv/kv.go` - KV synchronization logic.
4. `config/config.go` - Configuration management.
5. `logging/logging.go` - Logging logic.

### Implementation Steps

1. Initialize the Go Module
  • Create a new Go module with `go mod init github.com/the-maldridge/vsync`.
  • Create the necessary directories and files.
2. Implement Authentication Logic
  • Implement the `auth` package for cert auth, with a `Login` that can be repeated to refresh the token.
  • Use the official Vault Go packages to authenticate and obtain a client.
3. Implement KV Synchronization Logic
  • Implement the `kv` package to handle the synchronization logic.
  • Implement functions to read data from the source Vault KV v1 and v2 prefixes.
  • Implement functions to write data to the target Vault KV v1 and v2 prefixes.
4. Implement Configuration Management
  • Implement the `config` package to handle the configuration of source and target Vaults and prefixes.
  • Use a YAML configuration file to store the configuration settings.
  • Parse the YAML file using the `github.com/goccy/go-yaml` package.
5. Implement Error Handling and Logging
  • Implement the `logging` package to handle error logging.
  • Use Go's built-in `log/slog` package for structured logging.
6. Implement the Main Application Logic
  • Implement the main application logic in the `main.go` file.
  • Parse the YAML configuration file and initialize the authentication client.
  • Call the KV synchronization logic to sync data from the source Vault to the target Vaults.
  • Implement a loop to continuously sync data at a specified interval, plus a `-once` flag for a single pass.
