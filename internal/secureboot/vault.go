// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package secureboot

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"strconv"
	"strings"

	vault "github.com/hashicorp/vault/api"
	"go.uber.org/zap"
)

// VaultOptions names the Vault Transit RSA keys the SecureBoot assets are signed with.
//
// Address and token are taken from the Vault environment, VAULT_ADDR and VAULT_TOKEN.
type VaultOptions struct {
	Mount          string
	SigningKeyName string
	PCRKeyName     string
}

// NewVaultService signs with the RSA keys of a Vault Transit engine:
// the private keys stay in Vault and the imager reaches them over its signer sockets.
func NewVaultService(ctx context.Context, logger *zap.Logger, opts VaultOptions, signingCertPath string) (*Service, error) {
	client, err := vault.NewClient(nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create Vault client: %w", err)
	}

	signingKey, err := newVaultSigner(ctx, client, opts.Mount, opts.SigningKeyName)
	if err != nil {
		return nil, err
	}

	pcrKey, err := newVaultSigner(ctx, client, opts.Mount, opts.PCRKeyName)
	if err != nil {
		return nil, err
	}

	logger.Info("SecureBoot assets are signed with Vault Transit keys",
		zap.String("address", client.Address()),
		zap.String("mount", opts.Mount),
		zap.String("signing_key", signingKey.name),
		zap.Int("signing_key_version", signingKey.version),
		zap.String("pcr_key", pcrKey.name),
		zap.Int("pcr_key_version", pcrKey.version),
	)

	return newSignerService(ctx, logger, signingKey, pcrKey, signingCertPath)
}

// vaultSigner is a keySigner for one version of a Vault Transit key.
type vaultSigner struct {
	client  *vault.Client
	pub     *rsa.PublicKey
	mount   string
	name    string
	version int
}

// newVaultSigner returns a keySigner pinned to the latest version of the Transit key name.
func newVaultSigner(ctx context.Context, client *vault.Client, mount, name string) (*vaultSigner, error) {
	secret, err := client.Logical().ReadWithContext(ctx, mount+"/keys/"+name)
	if err != nil {
		return nil, fmt.Errorf("read Vault Transit key %s: %w", name, err)
	}

	if secret == nil {
		return nil, fmt.Errorf("read Vault Transit key %s: not found", name)
	}

	latest := fmt.Sprint(secret.Data["latest_version"])

	version, err := strconv.Atoi(latest)
	if err != nil {
		return nil, fmt.Errorf("read Vault Transit key %s: latest version: %w", name, err)
	}

	keys, _ := secret.Data["keys"].(map[string]any) //nolint:errcheck
	key, _ := keys[latest].(map[string]any)         //nolint:errcheck
	publicKey, _ := key["public_key"].(string)      //nolint:errcheck

	block, _ := pem.Decode([]byte(publicKey))
	if block == nil {
		return nil, fmt.Errorf("vault Transit key %s has no public key, expected an RSA key", name)
	}

	pub, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("vault Transit key %s: %w", name, err)
	}

	rsaPub, ok := pub.(*rsa.PublicKey)
	if !ok {
		return nil, fmt.Errorf("vault Transit key %s: expected an RSA key, got %T", name, pub)
	}

	return &vaultSigner{client: client, pub: rsaPub, mount: mount, name: name, version: version}, nil
}

func (s *vaultSigner) Public() *rsa.PublicKey {
	return s.pub
}

func (s *vaultSigner) Sign(ctx context.Context, digest []byte, opts crypto.SignerOpts) ([]byte, error) {
	data := map[string]any{
		"input":               base64.StdEncoding.EncodeToString(digest),
		"prehashed":           true,
		"key_version":         s.version,
		"signature_algorithm": "pkcs1v15",
	}

	switch opts.HashFunc() { //nolint:exhaustive
	case crypto.SHA256:
		data["hash_algorithm"] = "sha2-256"
	case crypto.SHA384:
		data["hash_algorithm"] = "sha2-384"
	case crypto.SHA512:
		data["hash_algorithm"] = "sha2-512"
	default:
		return nil, fmt.Errorf("unsupported hash %s", opts.HashFunc())
	}

	if _, ok := opts.(*rsa.PSSOptions); ok {
		data["signature_algorithm"] = "pss"
		data["salt_length"] = "hash"
	}

	secret, err := s.client.Logical().WriteWithContext(ctx, s.mount+"/sign/"+s.name, data)
	if err != nil {
		return nil, fmt.Errorf("vault Transit sign with %s: %w", s.name, err)
	}

	if secret == nil {
		return nil, fmt.Errorf("vault Transit sign with %s returned no data", s.name)
	}

	// the signature reads vault:v<version>:<base64>
	signature, _ := secret.Data["signature"].(string) //nolint:errcheck

	_, encoded, ok := strings.Cut(strings.TrimPrefix(signature, "vault:"), ":")
	if !ok {
		return nil, fmt.Errorf("vault Transit sign with %s returned an unexpected signature", s.name)
	}

	return base64.StdEncoding.DecodeString(encoded)
}
