# API Versioning & Compatibility Policy

## Purpose

This policy defines compatibility guarantees for external consumers of File Engine HTTP/gRPC APIs.

## HTTP endpoint versioning (`/v1`)

- Stable public HTTP routes are namespaced under `/v1`.
- **No breaking change is allowed within `/v1`**.
- Breaking changes include:
  - removing or renaming a route,
  - removing response fields,
  - changing field type/shape incompatibly,
  - changing stable error envelope fields (`error.code`, `error.reason`, `error.request_id`, `error.correlation_id`) for authz-deny paths.
- Any breaking behavior requires a new API version namespace (for example `/v2`).

### Route classification

The two declared gateway bindings and direct endpoints retain their supported
methods and payloads. Unknown routes no longer fall through to the gateway.
Clients should expect 404 or 405 for unregistered paths or unsupported gateway
verbs. Use the declared method directly. An encoded slash in a task ID or a
method override is outside the supported gateway contract.
See the [authorization inventory](api_storage_authz.md#authorization-inventory-cl-083).

### Direct HTTP downloads

`GET /v1/objects:download` retains its query parameter, binary success response
and plain-text error format. The File Engine now enforces the documented tenant
boundary on this route. A role or ACL grant alone no longer suffices. Requests
outside the tenant namespace return 400, non-members receive 403 and a missing
or failing membership resolver returns 503. This includes deployments without
PostgreSQL or any usable `TENANT_MEMBERSHIPS` mapping. An explicit deny-all
resolver returns 403. A streaming failure before any bytes are sent returns
500. After streaming begins, the server aborts the response on failure.
Before rollout, verify server-side
membership for each intended reader. The gRPC contract is unchanged.

The download audit change preserves these HTTP statuses and gRPC wire shapes.
Audit consumers should count only `object.download` as completed. The
[download event contract](api_storage_authz.md#download-audit-contract-cl-022)
distinguishes attempts, failures and denials.

### Upload completion responses

The v1 [session lifetime](api-reference.md#resumable-session-lifetime) bounds
previously indefinite idle retention. Clients that pause for 30 minutes must
handle session loss. Sealed sessions reject conflicting writes with 409.
Admission throttles retain the existing 429 envelope. No route, protobuf
field or success payload changes.

Direct upload (`/v1/objects:upload`) retains HTTP 201 and resumable completion
(`/v1/uploads/{id}:complete`) retains HTTP 200 with `status: completed` when
publication and staging cleanup both succeed.

If publication succeeds but staging cleanup cannot be confirmed, both routes
return HTTP 202 with `status: published_cleanup_pending` and a stable
`operation_id`. Resumable completion keeps its existing response fields.
The scan verdict describes the content independently of cleanup. Clients
that check for a single success code must also handle this outcome before
rollout. See [upload client guidance](client-sdks.md#upload-and-quarantine-restore-compatibility).

An uncertain publication or a replay of a receipt closed without publication
returns HTTP 409. The original key stays reserved. Administrative decisions
use [PATCH on the local retirement endpoint](api-reference.md#local-publication-reconciliation).
The existing GET inventory and POST retirement remain separate.
The additive `inspect_stages`, `abandon_stage` and `rebind_stage_policy` actions use that same
administrative PATCH endpoint. They do not restore upload sessions or
change public upload response fields. Manual scan DLQ resolution can
return 409 if local stage ownership cannot be established.

The additive administrative `stage_usage` action uses the same authorization
and audit checks. Staging limits reuse HTTP 429 for quota exhaustion.

## Proto/gRPC evolution rules

- Proto changes must preserve backward compatibility for existing field numbers and service method contracts.
- Never reuse or repurpose field numbers; reserve removed field numbers/names.
- Additive changes (new optional fields, new RPCs) are allowed in the current major version.
- Breaking RPC or message changes require a new versioned service/package and corresponding HTTP namespace transition plan.
- Proto mirrors must stay synchronized:
  - `file-engine/api/proto/fileengine.proto`
  - `file-engine/proto/fileengine.proto`

## Compatibility gate

Compatibility is enforced via frozen golden fixtures for key endpoints:

- upload lifecycle (`initiate` and `complete` response contracts),
- readiness endpoint (`/readyz`),
- authz deny envelope shape (`AUTHZ_DENY`).

Run the golden tests locally with `GITHUB_BASE_REF` unset.

```bash
./scripts/check-api-compatibility.sh
```

On pull requests, the script also checks the committed diff from the merge base
of `origin/$GITHUB_BASE_REF` and `HEAD`.
CI enforcement adds a policy guard for pull requests: when `/v1` surface files change (`server.go`, `upload_http.go`, `admin_http.go`, or proto mirrors), the PR requires updates to both of the following.

- `docs/api-versioning-policy.md`
- At least one consumer-facing compatibility doc (`README.md`, `docs/client-sdks.md`, `docs/route-maturity-matrix.md`, or `docs/generated/endpoint-inventory.md`).

The gate checks file paths, so it also covers internal refactors. Document
the consumer impact even when request paths and payloads stay unchanged.

The separate admin endpoint `POST /admin/v1/quarantine:restore` still accepts
`force_reprocess` for compatibility. Restoration now requires a fresh clean
scan whether the caller sends `true`, sends `false` or omits the field.

To reproduce the PR check for a branch targeting `main`, use a checkout that
includes the current base branch in its history. Uncommitted edits are excluded.

```bash
GITHUB_BASE_REF=main ./scripts/check-api-compatibility.sh
```

## Deprecation process

1. Mark behavior/field as deprecated in docs and changelog.
2. Add migration guidance and replacement path.
3. Keep deprecated behavior for at least one minor release train.
4. Remove only when a new major API version is available and communicated.

### Folder caller attribution

The legacy `requestedBy` request field remains accepted but no longer overrides the verified File Engine actor. Callers should omit it. Stage/prod Laravel routes require an individual bearer credential; shared demo substitution is disabled.
