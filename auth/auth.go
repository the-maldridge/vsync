// Package auth builds authenticated Vault API clients using TLS
// certificate auth only.
package auth

import (
	"context"
	"fmt"

	"github.com/hashicorp/vault/api"
	"github.com/hashicorp/vault/api/auth/cert"

	"github.com/the-maldridge/vsync/config"
)

// Build creates an authenticated Vault client for the given Vault
// configuration. It connects over TLS with the configured client
// certificate, then logs in via the Vault cert auth method.
func Build(ctx context.Context, vault config.VaultConfig) (*api.Client, error) {
	label := Label(vault)

	tlsCfg := &api.TLSConfig{
		CACert:        vault.TLS.CACert,
		CAPath:        vault.TLS.CAPath,
		ClientCert:    vault.TLS.ClientCert,
		ClientKey:     vault.TLS.ClientKey,
		TLSServerName: vault.TLS.TLSServerName,
		Insecure:      vault.TLS.Insecure,
	}

	client, err := cert.NewDefaultCertAuthClient(vault.Address, tlsCfg)
	if err != nil {
		return nil, fmt.Errorf("vault %q: create TLS client: %w", label, err)
	}

	if err := Login(ctx, client, vault); err != nil {
		return nil, err
	}
	return client, nil
}

// Login performs a cert auth login on an existing client and installs
// the resulting token on it. Call it again to replace a token that has
// expired or been revoked; cert login is cheap and needs no old token.
func Login(ctx context.Context, client *api.Client, vault config.VaultConfig) error {
	label := Label(vault)

	opts := []cert.LoginOption{cert.WithMountPath(vault.Cert.MountPath)}
	if vault.Cert.Role != "" {
		opts = append(opts, cert.WithRole(vault.Cert.Role))
	}

	method, err := cert.NewCertAuth(opts...)
	if err != nil {
		return fmt.Errorf("vault %q: build cert auth method: %w", label, err)
	}

	secret, err := client.Auth().Login(ctx, method)
	if err != nil {
		return fmt.Errorf("vault %q: cert auth login: %w", label, err)
	}
	if secret == nil || secret.Auth == nil || secret.Auth.ClientToken == "" {
		return fmt.Errorf("vault %q: cert auth login returned no token", label)
	}
	return nil
}

// Label returns the human-readable name of a Vault for logs and errors.
func Label(vault config.VaultConfig) string {
	if vault.Name != "" {
		return vault.Name
	}
	return vault.Address
}
