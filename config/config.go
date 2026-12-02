// Package config defines the vsync configuration model and YAML loading.
package config

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/goccy/go-yaml"
)

// MinSyncInterval is the shortest allowed sync interval, global or
// per prefix, so a typo cannot hammer Vault.
const MinSyncInterval = time.Second

// Config is the top-level vsync configuration.
type Config struct {
	// SyncInterval is how often each prefix is synchronized, unless the
	// prefix sets its own sync_interval.
	SyncInterval time.Duration `yaml:"sync_interval"`

	// Source is the source Vault cluster to read from.
	Source VaultConfig `yaml:"source"`

	// Targets are the target Vault clusters to write to.
	Targets []VaultConfig `yaml:"targets"`

	// Prefixes are the KV prefixes to synchronize.
	Prefixes []PrefixConfig `yaml:"prefixes"`

	// LogLevel controls log verbosity: debug, info, warn, error.
	LogLevel string `yaml:"log_level"`

	// LogFormat controls log output: text or json.
	LogFormat string `yaml:"log_format"`
}

// VaultConfig describes a single Vault cluster (source or target).
type VaultConfig struct {
	// Name is an optional human-readable identifier used in logs.
	Name string `yaml:"name"`

	// Address is the Vault server address, e.g. https://vault.example.com:8200.
	Address string `yaml:"address"`

	// TLS holds the client TLS settings (certificate auth).
	TLS TLSConfig `yaml:"tls"`

	// Cert holds the cert auth method settings.
	Cert CertConfig `yaml:"cert"`
}

// TLSConfig holds client TLS settings for certificate-based authentication.
type TLSConfig struct {
	// CACert is the path to a PEM CA certificate file.
	CACert string `yaml:"ca_file"`

	// CAPath is the path to a directory of PEM CA files.
	CAPath string `yaml:"ca_path"`

	// ClientCert is the path to the client certificate PEM file.
	ClientCert string `yaml:"client_cert_file"`

	// ClientKey is the path to the client private key PEM file.
	ClientKey string `yaml:"client_key_file"`

	// TLSServerName is the SNI server name to use when connecting via TLS.
	TLSServerName string `yaml:"tls_server_name"`

	// Insecure disables TLS certificate verification.
	Insecure bool `yaml:"insecure"`
}

// CertConfig holds Vault cert auth method settings.
type CertConfig struct {
	// MountPath is the cert auth mount path (defaults to "cert").
	MountPath string `yaml:"mount_path"`

	// Role is the optional cert auth role name.
	Role string `yaml:"role"`
}

// PrefixConfig describes a single KV prefix to synchronize.
type PrefixConfig struct {
	// Path is the prefix path, relative to the KV mount.
	Path string `yaml:"path"`

	// KVVersion is the KV engine version (1 or 2) used on both sides.
	KVVersion int `yaml:"kv_version"`

	// SourceMount is the KV mount on the source Vault (defaults to "secret").
	SourceMount string `yaml:"source_mount"`

	// TargetMount is the KV mount on the target Vault (defaults to "secret").
	TargetMount string `yaml:"target_mount"`

	// SyncInterval overrides the top-level sync_interval for this
	// prefix. Zero means inherit the top-level value.
	SyncInterval time.Duration `yaml:"sync_interval"`

	// AlwaysWrite disables skipping of unchanged secrets: every secret is
	// written to every target on every pass. By default a secret whose
	// data already matches the target is not rewritten.
	AlwaysWrite bool `yaml:"always_write"`

	// Prune deletes secrets under this prefix on each target that no
	// longer exist on the source. Off by default; see the README.
	Prune bool `yaml:"prune"`
}

// Load reads and parses the YAML configuration at path.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config %s: %w", path, err)
	}
	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse config %s: %w", path, err)
	}
	cfg.applyDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func (c *Config) applyDefaults() {
	if c.SyncInterval <= 0 {
		c.SyncInterval = 5 * time.Minute
	}
	if c.LogLevel == "" {
		c.LogLevel = "info"
	}
	if c.LogFormat == "" {
		c.LogFormat = "text"
	}
	for i := range c.Targets {
		c.Targets[i].applyDefaults()
	}
	c.Source.applyDefaults()
	for i := range c.Prefixes {
		c.Prefixes[i].applyDefaults()
		if c.Prefixes[i].SyncInterval == 0 {
			c.Prefixes[i].SyncInterval = c.SyncInterval
		}
	}
}

func (v *VaultConfig) applyDefaults() {
	if v.Cert.MountPath == "" {
		v.Cert.MountPath = "cert"
	}
}

func (p *PrefixConfig) applyDefaults() {
	if p.SourceMount == "" {
		p.SourceMount = "secret"
	}
	if p.TargetMount == "" {
		p.TargetMount = "secret"
	}
}

// Validate checks the configuration for required values and consistency.
func (c *Config) Validate() error {
	var errs []error

	if strings.TrimSpace(c.Source.Address) == "" {
		errs = append(errs, errors.New("source.address is required"))
	}
	if len(c.Targets) == 0 {
		errs = append(errs, errors.New("at least one target is required"))
	}
	if len(c.Prefixes) == 0 {
		errs = append(errs, errors.New("at least one prefix is required"))
	}
	if c.SyncInterval <= 0 {
		errs = append(errs, errors.New("sync_interval must be positive"))
	} else if c.SyncInterval < MinSyncInterval {
		errs = append(errs, fmt.Errorf("sync_interval must be at least %s", MinSyncInterval))
	}

	if err := c.Source.validateVault("source"); err != nil {
		errs = append(errs, err)
	}
	for i, t := range c.Targets {
		if err := t.validateVault(fmt.Sprintf("targets[%d]", i)); err != nil {
			errs = append(errs, err)
		}
	}
	for i, p := range c.Prefixes {
		if err := p.validatePrefix(fmt.Sprintf("prefixes[%d]", i)); err != nil {
			errs = append(errs, err)
		}
	}

	return errors.Join(errs...)
}

func (v VaultConfig) validateVault(label string) error {
	var errs []error
	if strings.TrimSpace(v.Address) == "" {
		errs = append(errs, fmt.Errorf("%s.address is required", label))
	}
	if strings.TrimSpace(v.TLS.ClientCert) == "" {
		errs = append(errs, fmt.Errorf("%s.tls.client_cert_file is required", label))
	}
	if strings.TrimSpace(v.TLS.ClientKey) == "" {
		errs = append(errs, fmt.Errorf("%s.tls.client_key_file is required", label))
	}
	return errors.Join(errs...)
}

func (p PrefixConfig) validatePrefix(label string) error {
	var errs []error
	if strings.TrimSpace(p.Path) == "" {
		errs = append(errs, fmt.Errorf("%s.path is required", label))
	}
	if p.KVVersion != 1 && p.KVVersion != 2 {
		errs = append(errs, fmt.Errorf("%s.kv_version must be 1 or 2, got %d", label, p.KVVersion))
	}
	// Zero means inherit the top-level interval.
	if p.SyncInterval < 0 {
		errs = append(errs, fmt.Errorf("%s.sync_interval must be positive", label))
	} else if p.SyncInterval > 0 && p.SyncInterval < MinSyncInterval {
		errs = append(errs, fmt.Errorf("%s.sync_interval must be at least %s", label, MinSyncInterval))
	}
	if p.Prune && strings.Trim(p.Path, "/ ") == "" {
		// An empty root would make prune walk the entire target mount.
		errs = append(errs, fmt.Errorf("%s.prune requires a non-empty path", label))
	}
	return errors.Join(errs...)
}
