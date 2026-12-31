#!/usr/bin/env bash
set -euo pipefail

COMPOSE="docker compose --profile oidc -f docker-compose.yml -f scripts/e2e/oidc-backend.override.yml"
E2E_TIMEOUT_SECONDS="${OIDC_E2E_TIMEOUT_SECONDS:-180}"

command -v openssl >/dev/null || { echo "OpenSSL is required for the disposable OIDC TLS fixture" >&2; exit 1; }
command -v go >/dev/null && command -v gofmt >/dev/null || { echo "Go and gofmt are required for the live SDK fixture" >&2; exit 1; }
OIDC_TLS_DIR="$(mktemp -d -t oidc-tls.XXXXXX)"
export OIDC_TLS_DIR

cleanup() {
    result=$?
    if [[ "$result" != 0 ]]; then
        ${COMPOSE} logs --tail=80 >&2 || true
    fi
    ${COMPOSE} down -v --remove-orphans || result=$?
    rm -rf "$OIDC_TLS_DIR"
    exit "$result"
}
trap cleanup EXIT

# Ephemeral credentials are confined to this fixture and never committed.
(
    umask 077
    openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj "/CN=OIDC E2E CA" \
        -addext "basicConstraints=critical,CA:TRUE" -addext "keyUsage=critical,keyCertSign,cRLSign" \
        -keyout "$OIDC_TLS_DIR/ca-key.pem" -out "$OIDC_TLS_DIR/ca.pem"
    openssl req -new -newkey rsa:2048 -nodes -subj "/CN=file-engine.internal" \
        -keyout "$OIDC_TLS_DIR/server-key.pem" -out "$OIDC_TLS_DIR/server.csr"
    openssl x509 -req -days 1 -in "$OIDC_TLS_DIR/server.csr" \
        -CA "$OIDC_TLS_DIR/ca.pem" -CAkey "$OIDC_TLS_DIR/ca-key.pem" -CAcreateserial \
        -extfile <(printf '%s\n' 'subjectAltName=DNS:file-engine.internal' 'basicConstraints=critical,CA:FALSE' \
            'keyUsage=critical,digitalSignature,keyEncipherment' 'extendedKeyUsage=serverAuth') \
        -out "$OIDC_TLS_DIR/server.pem"
    chmod 644 "$OIDC_TLS_DIR/ca.pem" "$OIDC_TLS_DIR/server.pem"
)

# Compile before starting services or obtaining the short-lived fixture token.
(
    cd file-engine
    if [[ -n "$(gofmt -l client/live_contract_test.go)" ]]; then
        echo "Live SDK fixture requires gofmt" >&2
        exit 1
    fi
    go test -tags api_contract_live -c -o "$OIDC_TLS_DIR/sdk-contract.test" ./client
)

${COMPOSE} build keycloak postgres redis file-engine file-engine-worker backend
${COMPOSE} up -d keycloak postgres redis file-engine file-engine-worker file-engine-tls backend

./scripts/wait-for-http.sh http://localhost:8082/realms/file-engine/.well-known/openid-configuration 120
./scripts/wait-for-http.sh http://localhost:8080/readyz 120

./scripts/wait-for-http.sh http://localhost:8081/healthz 120
${COMPOSE} exec -T backend curl --fail --silent --show-error --retry 10 --retry-connrefused --retry-delay 1 \
    --noproxy '*' --cacert /etc/file-engine/ca.pem https://file-engine.internal:8443/readyz
timeout --signal=TERM "${E2E_TIMEOUT_SECONDS}" ./scripts/e2e/oidc_login_and_call_engine.sh
timeout --signal=TERM "${E2E_TIMEOUT_SECONDS}" python3 scripts/e2e/oidc_caller_identity.py

# A new fixture access token stays in the process environment; never print it.
contract_token="$(PYTHONPATH=scripts/e2e python3 -c 'from oidc_caller_identity import token; print(token("dev-admin")[0])')"
FSM_LIVE_TOKEN="$contract_token" "$OIDC_TLS_DIR/sdk-contract.test" -test.v -test.run '^TestLiveSDKContract$' -test.timeout=90s | tee "$OIDC_TLS_DIR/sdk-contract.log"
unset contract_token
grep -q 'SDK_CONTRACT_OK' "$OIDC_TLS_DIR/sdk-contract.log"
