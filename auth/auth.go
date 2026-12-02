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
	label := vault.Name
	if label == "" {
		label = vault.Address
	}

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

	opts := []cert.LoginOption{cert.WithMountPath(vault.Cert.MountPath)}
	if vault.Cert.Role != "" {
		opts = append(opts, cert.WithRole(vault.Cert.Role))
	}

	method, err := cert.NewCertAuth(opts...)
	if err != nil {
		return nil, fmt.Errorf("vault %q: build cert auth method: %w", label, err)
	}

	secret, err := client.Auth().Login(ctx, method)
	if err != nil {
		return nil, fmt.Errorf("vault %q: cert auth login: %w", label, err)
	}

	// Login already sets the token on the client; this is a defensive
	// check in case a future auth method returns the token without
	// applying it.
	if secret != nil && secret.Auth != nil && secret.Auth.ClientToken != "" {
		client.SetToken(secret.Auth.ClientToken)
	}

	return client, nil
}
