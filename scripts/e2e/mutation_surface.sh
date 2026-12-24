#!/usr/bin/env bash
set -euo pipefail

BACKEND_URL="${BACKEND_URL:-http://localhost:8081}"
mutation_transport=()
if [[ -n "${MUTATION_BEARER_TOKEN:-}" ]]; then
  if [[ "${BACKEND_URL,,}" =~ ^http://(localhost|127\.0\.0\.1|\[::1\])(:[0-9]+)?(/|$) ]]; then
    mutation_transport=(--noproxy '*')
  elif [[ "${BACKEND_URL,,}" != https://* ]]; then
    echo "MUTATION_BEARER_TOKEN requires HTTPS unless BACKEND_URL uses loopback HTTP." >&2
    exit 1
  fi
else
  if [[ "$BACKEND_URL" != http://localhost:8081 ]]; then
    echo "Set MUTATION_BEARER_TOKEN for a custom BACKEND_URL." >&2
    exit 1
  fi
  if ! docker compose exec -T backend sh -c 'test -n "$FILE_ENGINE_BEARER_TOKEN"'; then
    echo "Start the local backend with docker compose up -d backend or set MUTATION_BEARER_TOKEN." >&2
    exit 1
  fi
fi

run_nonce="$(date +%s)-$$"

src="/tenants/acme/docs/mutation-${run_nonce}.txt"
dst="/tenants/acme/docs/mutation-${run_nonce}-renamed.txt"

initiate_upload() {
  local upload_path="$1"
  local response
  response="$(curl -fsS -X POST "${BACKEND_URL}/uploads/initiate" \
    -H 'Content-Type: application/json' -d "{\"path\":\"${upload_path}\"}")" || {
    echo "Upload initiation failed. Check backend health at ${BACKEND_URL}/healthz. For local setup run docker compose up -d backend." >&2
    return 1
  }
  python3 -c '
import json, sys
try:
    upload_id = json.load(sys.stdin)["upload_id"]
except (ValueError, KeyError, TypeError):
    sys.exit("Upload initiation expected a JSON response with upload_id")
if not isinstance(upload_id, str) or not upload_id:
    sys.exit("Upload initiation returned an invalid upload_id")
print(upload_id)
' <<< "$response"
}

mutation_request() {
  local action="$1" payload="$2" expected="$3" response code
  local args=(-sS -w '\n%{http_code}' -H 'Content-Type: application/json' -d "$payload")
  if [[ -n "${MUTATION_BEARER_TOKEN:-}" ]]; then
    response="$(curl -q "${mutation_transport[@]}" -H @- "${args[@]}" "${BACKEND_URL}/objects/$action" <<< "Authorization: Bearer ${MUTATION_BEARER_TOKEN}")"
  else
    # The Compose credential stays in the container and only goes to loopback.
    response="$(docker compose exec -T backend sh -eu -c '
      printf "Authorization: Bearer %s\\n" "$FILE_ENGINE_BEARER_TOKEN" |
        curl -q --noproxy "*" -H @- "$@"
    ' sh "${args[@]}" "http://127.0.0.1:8081/objects/$action")"
  fi
  code="${response##*$'\n'}"
  if [[ ! "$code" =~ ^($expected)$ ]]; then
    printf '%s returned HTTP %s\n%s\n' "$action" "$code" "${response%$'\n'*}" >&2
    return 1
  fi
}

echo "[1/4] seed upload"
init_id="$(initiate_upload "$src")"
curl -fsS -o /dev/null -X PUT "${BACKEND_URL}/uploads/${init_id}/chunk?offset=0" --data-binary 'clean-data'
curl -fsS -o /dev/null -X POST "${BACKEND_URL}/uploads/${init_id}/complete"

echo "[2/4] move/rename"
mutation_request move "{\"sourcePath\":\"${src}\",\"destinationPath\":\"${dst}\"}" '200'

echo "[3/4] delete with governance enforcement"
mutation_request delete "{\"path\":\"${dst}\"}" '200|204'

echo "[4/4] deny restoration of still-infected quarantine content"
dirty="/tenants/acme/docs/mutation-${run_nonce}-eicar.txt"
qid="$(initiate_upload "$dirty")"
curl -fsS -o /dev/null -X PUT "${BACKEND_URL}/uploads/${qid}/chunk?offset=0" --data-binary 'dummy'
complete_code="$(curl -sS -o /tmp/quarantine-complete.json -w '%{http_code}' -X POST "${BACKEND_URL}/uploads/${qid}/complete")"
[[ "$complete_code" == "403" ]] || { cat /tmp/quarantine-complete.json; exit 1; }
mutation_request restore "{\"path\":\"${dirty}\",\"forceReprocess\":false}" '409'

echo "MUTATION_SURFACE_OK"
