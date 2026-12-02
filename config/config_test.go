package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

const minimalConfig = `
source:
  address: https://source.example.com:8200
  tls:
    client_cert_file: /tmp/client.pem
    client_key_file: /tmp/client-key.pem
targets:
  - address: https://target.example.com:8200
    tls:
      client_cert_file: /tmp/client.pem
      client_key_file: /tmp/client-key.pem
prefixes:
  - path: exports/app-a
    kv_version: 2
`

func TestLoadExample(t *testing.T) {
	cfg, err := Load("../config.example.yaml")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Source.Address != "https://source.example.com:8200" {
		t.Errorf("source address = %q", cfg.Source.Address)
	}
	if got, want := len(cfg.Targets), 2; got != want {
		t.Fatalf("targets = %d, want %d", got, want)
	}
	if got, want := len(cfg.Prefixes), 2; got != want {
		t.Fatalf("prefixes = %d, want %d", got, want)
	}
	if cfg.SyncInterval != 5*time.Minute {
		t.Errorf("sync_interval = %s, want 5m", cfg.SyncInterval)
	}
	if cfg.Prefixes[0].KVVersion != 2 || cfg.Prefixes[1].KVVersion != 1 {
		t.Errorf("kv versions = %d, %d, want 2, 1", cfg.Prefixes[0].KVVersion, cfg.Prefixes[1].KVVersion)
	}
	if cfg.Prefixes[0].SourceMount != "secret" || cfg.Prefixes[0].TargetMount != "secret" {
		t.Errorf("prefix[0] mounts = %q/%q, want secret/secret", cfg.Prefixes[0].SourceMount, cfg.Prefixes[0].TargetMount)
	}
	if cfg.Source.Cert.MountPath != "cert" {
		t.Errorf("source cert mount = %q, want cert", cfg.Source.Cert.MountPath)
	}
	if cfg.Targets[0].TLS.CACert != "/etc/vsync/replica-a-ca.pem" {
		t.Errorf("target[0] ca_file = %q", cfg.Targets[0].TLS.CACert)
	}
}

func TestLoadMinimal(t *testing.T) {
	cfg, err := Load(writeConfig(t, minimalConfig))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.SyncInterval != 5*time.Minute {
		t.Errorf("sync_interval = %s, want 5m (default)", cfg.SyncInterval)
	}
	if cfg.LogLevel != "info" {
		t.Errorf("log_level = %q, want info (default)", cfg.LogLevel)
	}
	if cfg.LogFormat != "text" {
		t.Errorf("log_format = %q, want text (default)", cfg.LogFormat)
	}
	if cfg.Source.Cert.MountPath != "cert" {
		t.Errorf("source cert mount = %q, want cert (default)", cfg.Source.Cert.MountPath)
	}
	if cfg.Targets[0].Cert.MountPath != "cert" {
		t.Errorf("target cert mount = %q, want cert (default)", cfg.Targets[0].Cert.MountPath)
	}
	p := cfg.Prefixes[0]
	if p.SourceMount != "secret" || p.TargetMount != "secret" {
		t.Errorf("prefix mounts = %q/%q, want secret/secret (defaults)", p.SourceMount, p.TargetMount)
	}
}

func TestLoadExplicitInterval(t *testing.T) {
	cfg, err := Load(writeConfig(t, "sync_interval: 30s\n"+minimalConfig))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.SyncInterval != 30*time.Second {
		t.Errorf("sync_interval = %s, want 30s", cfg.SyncInterval)
	}
}

func TestLoadMissingFile(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "nope.yaml")); err == nil {
		t.Fatal("Load of missing file: want error, got nil")
	}
}

func TestLoadParseError(t *testing.T) {
	path := writeConfig(t, "source: [unclosed")
	if _, err := Load(path); err == nil {
		t.Fatal("Load of invalid YAML: want error, got nil")
	}
}

func validConfig() *Config {
	vault := VaultConfig{
		Address: "https://vault.example.com:8200",
		TLS: TLSConfig{
			ClientCert: "/tmp/client.pem",
			ClientKey:  "/tmp/client-key.pem",
		},
	}
	return &Config{
		SyncInterval: time.Minute,
		Source:       vault,
		Targets:      []VaultConfig{vault},
		Prefixes:     []PrefixConfig{{Path: "exports", KVVersion: 2}},
	}
}

func TestValidate(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*Config)
		wantErr string
	}{
		{
			name:   "valid",
			mutate: func(c *Config) {},
		},
		{
			name: "missing source address",
			mutate: func(c *Config) {
				c.Source.Address = ""
			},
			wantErr: "source.address is required",
		},
		{
			name: "zero targets",
			mutate: func(c *Config) {
				c.Targets = nil
			},
			wantErr: "at least one target is required",
		},
		{
			name: "zero prefixes",
			mutate: func(c *Config) {
				c.Prefixes = nil
			},
			wantErr: "at least one prefix is required",
		},
		{
			name: "negative sync interval",
			mutate: func(c *Config) {
				c.SyncInterval = -time.Second
			},
			wantErr: "sync_interval must be positive",
		},
		{
			name: "sync interval below minimum",
			mutate: func(c *Config) {
				c.SyncInterval = time.Millisecond
			},
			wantErr: "sync_interval must be at least 1s",
		},
		{
			name: "negative prefix sync interval",
			mutate: func(c *Config) {
				c.Prefixes[0].SyncInterval = -time.Minute
			},
			wantErr: "prefixes[0].sync_interval must be positive",
		},
		{
			name: "prefix sync interval below minimum",
			mutate: func(c *Config) {
				c.Prefixes[0].SyncInterval = 500 * time.Millisecond
			},
			wantErr: "prefixes[0].sync_interval must be at least 1s",
		},
		{
			name: "bad kv version",
			mutate: func(c *Config) {
				c.Prefixes[0].KVVersion = 3
			},
			wantErr: "kv_version must be 1 or 2",
		},
		{
			name: "missing client cert",
			mutate: func(c *Config) {
				c.Source.TLS.ClientCert = ""
			},
			wantErr: "source.tls.client_cert_file is required",
		},
		{
			name: "missing client key on target",
			mutate: func(c *Config) {
				c.Targets[0].TLS.ClientKey = ""
			},
			wantErr: "targets[0].tls.client_key_file is required",
		},
		{
			name: "missing prefix path",
			mutate: func(c *Config) {
				c.Prefixes[0].Path = "  "
			},
			wantErr: "prefixes[0].path is required",
		},
		{
			name: "prune with root path",
			mutate: func(c *Config) {
				c.Prefixes[0].Path = "/"
				c.Prefixes[0].Prune = true
			},
			wantErr: "prefixes[0].prune requires a non-empty path",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			tt.mutate(cfg)
			err := cfg.Validate()
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("Validate: unexpected error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("Validate: want error containing %q, got nil", tt.wantErr)
			}
			if !contains(err.Error(), tt.wantErr) {
				t.Fatalf("Validate error %q does not contain %q", err.Error(), tt.wantErr)
			}
		})
	}
}

func TestValidateMultipleErrors(t *testing.T) {
	cfg := &Config{}
	err := cfg.Validate()
	if err == nil {
		t.Fatal("Validate of empty config: want error, got nil")
	}
	for _, want := range []string{"source.address", "at least one target", "at least one prefix", "sync_interval"} {
		if !contains(err.Error(), want) {
			t.Errorf("Validate error %q does not contain %q", err.Error(), want)
		}
	}
}

func TestApplyDefaults(t *testing.T) {
	cfg := &Config{
		Source:   VaultConfig{Address: "https://s:8200"},
		Targets:  []VaultConfig{{Address: "https://t:8200"}},
		Prefixes: []PrefixConfig{{Path: "p", KVVersion: 1}},
	}
	cfg.applyDefaults()

	if cfg.SyncInterval != 5*time.Minute {
		t.Errorf("SyncInterval = %s, want 5m", cfg.SyncInterval)
	}
	if cfg.LogLevel != "info" {
		t.Errorf("LogLevel = %q, want info", cfg.LogLevel)
	}
	if cfg.LogFormat != "text" {
		t.Errorf("LogFormat = %q, want text", cfg.LogFormat)
	}
	if cfg.Source.Cert.MountPath != "cert" {
		t.Errorf("Source.Cert.MountPath = %q, want cert", cfg.Source.Cert.MountPath)
	}
	if cfg.Targets[0].Cert.MountPath != "cert" {
		t.Errorf("Targets[0].Cert.MountPath = %q, want cert", cfg.Targets[0].Cert.MountPath)
	}
	p := cfg.Prefixes[0]
	if p.SourceMount != "secret" || p.TargetMount != "secret" {
		t.Errorf("Prefixes[0] mounts = %q/%q, want secret/secret", p.SourceMount, p.TargetMount)
	}

	// Explicit values must be preserved.
	cfg2 := &Config{
		SyncInterval: 9 * time.Minute,
		LogLevel:     "debug",
		LogFormat:    "json",
		Source:       VaultConfig{Cert: CertConfig{MountPath: "auth/cert"}},
	}
	cfg2.applyDefaults()
	if cfg2.SyncInterval != 9*time.Minute || cfg2.LogLevel != "debug" || cfg2.LogFormat != "json" {
		t.Errorf("explicit values clobbered: %+v", cfg2)
	}
	if cfg2.Source.Cert.MountPath != "auth/cert" {
		t.Errorf("explicit cert mount clobbered: %q", cfg2.Source.Cert.MountPath)
	}
}

func contains(haystack, needle string) bool {
	return len(needle) > 0 && (haystack == needle || indexOf(haystack, needle) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

func TestPruneParsedAndDefaultsOff(t *testing.T) {
	cfg, err := Load(writeConfig(t, minimalConfig+"  - path: other\n    kv_version: 1\n    prune: true\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Prefixes[0].Prune {
		t.Error("prune should default to false")
	}
	if !cfg.Prefixes[1].Prune {
		t.Error("prune: true not parsed")
	}
}

func TestPrefixSyncIntervalInheritsAndOverrides(t *testing.T) {
	cfg, err := Load(writeConfig(t, "sync_interval: 10m\n"+minimalConfig+
		"  - path: fast\n    kv_version: 1\n    sync_interval: 30s\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := cfg.Prefixes[0].SyncInterval; got != 10*time.Minute {
		t.Errorf("prefix without override = %s, want inherited 10m", got)
	}
	if got := cfg.Prefixes[1].SyncInterval; got != 30*time.Second {
		t.Errorf("prefix with override = %s, want 30s", got)
	}
}

func TestPrefixSyncIntervalInheritsDefaultGlobal(t *testing.T) {
	cfg, err := Load(writeConfig(t, minimalConfig))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := cfg.Prefixes[0].SyncInterval; got != 5*time.Minute {
		t.Errorf("prefix interval = %s, want default 5m", got)
	}
}

func TestAlwaysWriteParsedAndDefaultsOff(t *testing.T) {
	cfg, err := Load(writeConfig(t, minimalConfig+"  - path: other\n    kv_version: 1\n    always_write: true\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Prefixes[0].AlwaysWrite {
		t.Error("always_write should default to false")
	}
	if !cfg.Prefixes[1].AlwaysWrite {
		t.Error("always_write: true not parsed")
	}
}
