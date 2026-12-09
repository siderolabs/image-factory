// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package secureboot //nolint:testpackage

import (
	"crypto"
	"os"
	"testing"

	vault "github.com/hashicorp/vault/api"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zaptest"
)

// TestVaultIntegration signs with a real Vault, it is run by hack/dev/vault-integration.sh.
func TestVaultIntegration(t *testing.T) {
	certPath := os.Getenv("VAULT_INTEGRATION_CERT")
	if certPath == "" {
		t.Skip("run by hack/dev/vault-integration.sh")
	}

	t.Setenv("TMPDIR", t.TempDir())

	opts := VaultOptions{
		Mount:          "transit",
		SigningKeyName: os.Getenv("VAULT_INTEGRATION_SIGNING_KEY"),
		PCRKeyName:     os.Getenv("VAULT_INTEGRATION_PCR_KEY"),
	}

	svc, err := NewVaultService(t.Context(), zaptest.NewLogger(t), opts, certPath)
	require.NoError(t, err)

	hashes := []crypto.Hash{crypto.SHA256, crypto.SHA384, crypto.SHA512}

	signOverSockets(t, svc, hashes...)

	// the signers stay on the key versions found at startup
	client, err := vault.NewClient(nil)
	require.NoError(t, err)

	for _, name := range []string{opts.SigningKeyName, opts.PCRKeyName} {
		_, err = client.Logical().WriteWithContext(t.Context(), opts.Mount+"/keys/"+name+"/rotate", nil)
		require.NoError(t, err)
	}

	signOverSockets(t, svc, hashes...)
}
