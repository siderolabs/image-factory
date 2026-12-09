// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package secureboot //nolint:testpackage

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zaptest"
)

const (
	fakeVaultToken   = "vault-token"
	fakeVaultVersion = 2
)

// fakeVault serves the Transit key and sign endpoints for keys.
type fakeVault struct {
	t    *testing.T
	keys map[string]*rsa.PrivateKey
}

func (f *fakeVault) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var response any

	name, endpoint := filepath.Base(r.URL.Path), filepath.Dir(r.URL.Path)

	switch {
	case r.Header.Get("X-Vault-Token") != fakeVaultToken:
		http.Error(w, "permission denied", http.StatusForbidden)

		return
	case r.Method == http.MethodGet && endpoint == "/v1/transit/keys" && f.keys[name] != nil:
		response = f.key(f.keys[name])
	case r.Method == http.MethodPut && endpoint == "/v1/transit/sign" && f.keys[name] != nil:
		response = f.sign(r, f.keys[name])
	default:
		http.Error(w, r.Method+" "+r.URL.Path, http.StatusNotFound)

		return
	}

	w.Header().Set("Content-Type", "application/json")
	require.NoError(f.t, json.NewEncoder(w).Encode(response))
}

func (f *fakeVault) key(key *rsa.PrivateKey) any {
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(f.t, err)

	return map[string]any{"data": map[string]any{
		"type":           "rsa-2048",
		"latest_version": fakeVaultVersion,
		"keys": map[string]any{
			"1": map[string]any{"public_key": "rotated away"},
			"2": map[string]any{"public_key": string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))},
		},
	}}
}

func (f *fakeVault) sign(r *http.Request, key *rsa.PrivateKey) any {
	var payload struct {
		Input              string `json:"input"`
		HashAlgorithm      string `json:"hash_algorithm"`
		SignatureAlgorithm string `json:"signature_algorithm"`
		SaltLength         string `json:"salt_length"`
		KeyVersion         int    `json:"key_version"`
		Prehashed          bool   `json:"prehashed"`
	}

	require.NoError(f.t, json.NewDecoder(r.Body).Decode(&payload))
	assert.True(f.t, payload.Prehashed)
	assert.Equal(f.t, fakeVaultVersion, payload.KeyVersion)
	assert.Equal(f.t, "sha2-256", payload.HashAlgorithm)

	digest, err := base64.StdEncoding.DecodeString(payload.Input)
	require.NoError(f.t, err)

	var signature []byte

	switch payload.SignatureAlgorithm {
	case "pkcs1v15":
		signature, err = rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest)
	case "pss":
		assert.Equal(f.t, "hash", payload.SaltLength)

		signature, err = rsa.SignPSS(rand.Reader, key, crypto.SHA256, digest, &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash})
	default:
		f.t.Errorf("unexpected signature algorithm %q", payload.SignatureAlgorithm)
	}

	require.NoError(f.t, err)

	return map[string]any{"data": map[string]any{
		"signature": "vault:v2:" + base64.StdEncoding.EncodeToString(signature),
	}}
}

func TestVaultService(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())

	for _, env := range os.Environ() {
		if name, _, _ := strings.Cut(env, "="); strings.HasPrefix(name, "VAULT_") {
			t.Setenv(name, "")
		}
	}

	signingKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	pcrKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	cert := selfSigned(t, signingKey)

	fake := &fakeVault{t: t, keys: map[string]*rsa.PrivateKey{"uki": signingKey, "pcr": pcrKey}}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)

	t.Setenv("VAULT_ADDR", server.URL)
	t.Setenv("VAULT_TOKEN", fakeVaultToken)

	opts := VaultOptions{Mount: "transit", SigningKeyName: "uki", PCRKeyName: "pcr"}

	signingCertPath := filepath.Join(t.TempDir(), "signing.crt")
	require.NoError(t, os.WriteFile(signingCertPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}), 0o600))

	svc, err := NewVaultService(t.Context(), zaptest.NewLogger(t), opts, signingCertPath)
	require.NoError(t, err)

	// the Talos signerd client reaches Vault through the signer sockets
	signerCert, signerPCRKey := signOverSockets(t, svc, crypto.SHA256)
	assert.True(t, cert.Equal(signerCert))
	assert.True(t, pcrKey.PublicKey.Equal(signerPCRKey))
}
