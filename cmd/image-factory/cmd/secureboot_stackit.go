// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package cmd

import (
	"context"
	"fmt"

	"go.uber.org/zap"

	"github.com/siderolabs/image-factory/internal/secureboot"
)

// buildSecureBootServiceWithStackit prefers the Vault or STACKIT KMS backed SecureBoot service when
// one is configured and falls back to the upstream backends otherwise.
func buildSecureBootServiceWithStackit(ctx context.Context, logger *zap.Logger, opts Options) (*secureboot.Service, error) {
	var (
		svc *secureboot.Service
		err error
	)

	switch sb := opts.SecureBoot; {
	case sb.Enabled && sb.Vault.SigningKeyName != "":
		svc, err = secureboot.NewVaultService(ctx, logger, secureboot.VaultOptions(sb.Vault), sb.File.SigningCertPath)
	case sb.Enabled && sb.STACKITKMS.KeyID != "":
		svc, err = secureboot.NewStackitKMSService(
			ctx,
			logger,
			secureboot.StackitKMSOptions(sb.STACKITKMS),
			sb.File.SigningKeyPath,
			sb.File.SigningCertPath,
			sb.File.PCRKeyPath,
		)
	default:
		return buildSecureBootService(opts)
	}

	if err != nil {
		return nil, fmt.Errorf("failed to initialize SecureBoot service: %w", err)
	}

	return svc, nil
}
