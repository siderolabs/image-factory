// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package secureboot

import (
	"bytes"
	"context"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"os"
	"time"

	"github.com/stackitcloud/stackit-sdk-go/core/config"
	kms "github.com/stackitcloud/stackit-sdk-go/services/kms/v1api"
	"go.uber.org/zap"
)

// StackitKMSOptions names the STACKIT KMS symmetric key the SecureBoot key files are encrypted with.
//
// The key files contain the base64 ciphertext returned by the KMS encrypt operation.
// Credentials are taken from the STACKIT SDK environment.
type StackitKMSOptions struct {
	ProjectID  string
	Region     string
	KeyRingID  string
	KeyID      string
	KeyVersion int64
}

// kmsDecryptTimeout bounds the KMS decrypt calls at startup.
const kmsDecryptTimeout = time.Minute

// NewStackitKMSService is the file-based approach with the private keys encrypted by STACKIT KMS:
// the keys are decrypted at startup, kept in memory and served to the imager over its signer sockets.
func NewStackitKMSService(
	ctx context.Context,
	logger *zap.Logger,
	opts StackitKMSOptions,
	signingKeyPath, signingCertPath, pcrKeyPath string,
	kmsOpts ...config.ConfigurationOption,
) (*Service, error) {
	ctx, cancel := context.WithTimeout(ctx, kmsDecryptTimeout)
	defer cancel()

	client, err := kms.NewAPIClient(kmsOpts...)
	if err != nil {
		return nil, fmt.Errorf("failed to create STACKIT KMS client: %w", err)
	}

	signingKey, err := decryptKey(ctx, client, opts, signingKeyPath)
	if err != nil {
		return nil, err
	}

	pcrKey, err := decryptKey(ctx, client, opts, pcrKeyPath)
	if err != nil {
		return nil, err
	}

	logger.Info("SecureBoot keys decrypted with STACKIT KMS and kept in memory",
		zap.String("project_id", opts.ProjectID),
		zap.String("region", opts.Region),
		zap.String("key_ring_id", opts.KeyRingID),
		zap.String("key_id", opts.KeyID),
		zap.Int64("key_version", opts.KeyVersion),
	)

	return newSignerService(ctx, logger, memorySigner{signingKey}, memorySigner{pcrKey}, signingCertPath)
}

// decryptKey decrypts the KMS ciphertext at path and parses the RSA private key it contains.
func decryptKey(ctx context.Context, client *kms.APIClient, opts StackitKMSOptions, path string) (*rsa.PrivateKey, error) {
	ciphertext, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	decrypted, err := client.DefaultAPI.Decrypt(ctx, opts.ProjectID, opts.Region, opts.KeyRingID, opts.KeyID, opts.KeyVersion).
		DecryptPayload(kms.DecryptPayload{Data: string(bytes.TrimSpace(ciphertext))}).Execute()
	if err != nil {
		return nil, fmt.Errorf("STACKIT KMS decrypt of %s: %w", path, err)
	}

	keyPEM, err := base64.StdEncoding.DecodeString(decrypted.Data)
	if err != nil {
		return nil, fmt.Errorf("decode decrypted %s: %w", path, err)
	}

	block, _ := pem.Decode(keyPEM)
	if block == nil || block.Type != "RSA PRIVATE KEY" {
		return nil, fmt.Errorf("decrypted %s: expected a PEM encoded RSA PRIVATE KEY", path)
	}

	key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("decrypted %s: %w", path, err)
	}

	return key, nil
}
