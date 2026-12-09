#!/bin/sh

### Run the Vault SecureBoot signer against a real HashiCorp Vault.
###
### Starts a throwaway Vault dev server in a container, creates the two Transit RSA keys and a
### certificate for the signing key, then runs TestVaultIntegration against it. The certificate
### is made the way a real setup would do it: Transit issues a CSR for its key and a CA signs it,
### here a throwaway openssl CA.
###
### Usage: hack/dev/vault-integration.sh
###        CONTAINER_ENGINE defaults to podman, VAULT_IMAGE to docker.io/hashicorp/vault:latest.
###
### Needs a container engine, jq, openssl, curl and go.

set -eu

ENGINE="${CONTAINER_ENGINE:-podman}"
IMAGE="${VAULT_IMAGE:-docker.io/hashicorp/vault:latest}"
NAME="image-factory-vault-$$"
SIGNING_KEY="uki"
PCR_KEY="pcr"

die() {
    echo "error: $*" >&2
    exit 1
}

cleanup() {
    "${ENGINE}" rm -f "${NAME}" >/dev/null
    rm -rf "${WORK}"
}

api() {
    curl -fsS -H "X-Vault-Token: ${VAULT_TOKEN}" "$@"
}

cd "$(dirname "$0")/../.."

WORK="$(mktemp -d)"
trap cleanup EXIT

VAULT_TOKEN="$(openssl rand -hex 16)"
export VAULT_TOKEN

"${ENGINE}" run -d --name "${NAME}" -p 127.0.0.1::8200 \
    -e VAULT_DEV_ROOT_TOKEN_ID="${VAULT_TOKEN}" \
    -e VAULT_DEV_LISTEN_ADDRESS=0.0.0.0:8200 \
    "${IMAGE}" >/dev/null

VAULT_ADDR="http://$("${ENGINE}" port "${NAME}" 8200/tcp)"
export VAULT_ADDR

tries=0
until curl -fs -o /dev/null "${VAULT_ADDR}/v1/sys/health"; do
    tries=$((tries + 1))
    if [ "${tries}" -ge 30 ]; then
        die "Vault did not come up at ${VAULT_ADDR}"
    fi
    sleep 1
done

api -X POST -d '{"type":"transit"}' "${VAULT_ADDR}/v1/sys/mounts/transit"
api -X POST -d '{"type":"rsa-2048"}' -o /dev/null "${VAULT_ADDR}/v1/transit/keys/${SIGNING_KEY}"
api -X POST -d '{"type":"rsa-2048"}' -o /dev/null "${VAULT_ADDR}/v1/transit/keys/${PCR_KEY}"

api -X POST -d '{}' -o "${WORK}/csr.json" "${VAULT_ADDR}/v1/transit/keys/${SIGNING_KEY}/csr"
jq -r .data.csr "${WORK}/csr.json" >"${WORK}/signing.csr"

openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj "/CN=vault integration CA" \
    -keyout "${WORK}/ca.key" -out "${WORK}/ca.crt" 2>/dev/null
openssl x509 -req -days 1 -set_subject "/CN=vault integration signing" \
    -in "${WORK}/signing.csr" -CA "${WORK}/ca.crt" -CAkey "${WORK}/ca.key" -CAcreateserial \
    -out "${WORK}/signing.crt"

VAULT_INTEGRATION_CERT="${WORK}/signing.crt" \
    VAULT_INTEGRATION_SIGNING_KEY="${SIGNING_KEY}" \
    VAULT_INTEGRATION_PCR_KEY="${PCR_KEY}" \
    go test -count=1 -v -run '^TestVaultIntegration$' ./internal/secureboot/
