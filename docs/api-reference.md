# File Engine API Reference (gRPC + HTTP)

## Overview

The File Engine exposes a gRPC API and native HTTP routes. Only `CreateFolder` and `GetTaskStatus` have gRPC-Gateway bindings. Resumable uploads are a separate native HTTP contract, not bindings of the similarly named proto RPCs.
Create-folder returns a **Task ID** you can poll. Uploads use an `upload_id` or direct publication; object move, delete and restore are synchronous admin HTTP operations, not task-polling contracts.

Route maturity and claim mapping: [`docs/route-maturity-matrix.md`](route-maturity-matrix.md).

**Core domains:**

- Filesystem commands: create folders and upload lifecycle (`Initiate -> Upload chunk -> Complete`) are baseline-validated
- Tasks: async status (`queued/running/success/failed/quarantined`)
- Authorization: enforced at the **File Engine boundary** using **JWT → AuthContext** + **tenant membership** + **RBAC + path-based ACL (with inheritance)**

**Service communication:**

- Client → API: gRPC or HTTP/JSON
- API → Redis: enqueue tasks
- Worker → Storage backend: execute filesystem/object operations
- Postgres (optional): persist ACL rules and identity mappings; task status is stored in Redis

## Supported operation discovery

The proto descriptor is a wire inventory, not a feature advertisement. The
following classification applies to the current File Engine implementation.
See the [maturity matrix](route-maturity-matrix.md) for validation status.

| RPC | Supported transport | Successful response |
| --- | --- | --- |
| `CreateFolder` | gRPC unary; gateway POST /v1/folders | Queued task ID (HTTP 200, not completed mutation) |
| `GetTaskStatus` | gRPC unary; gateway GET /v1/tasks/{task_id} | Owner-visible task state (HTTP 200) |
| `ListObjects` | gRPC unary only | Items with best-effort metadata |
| `UploadObject` | gRPC unary only | Publication success bit; see cleanup trailers below |
| `DownloadObject` | gRPC server-streaming only | Byte chunks; check final stream status |
| `InitiateUpload` | Not implemented | gRPC Unimplemented after authentication and write permission checks against the normalized `target_path`; target-specific ACLs may return PermissionDenied before the stub; no session returned |
| `CompleteUpload` | Not implemented | gRPC Unimplemented after authentication and write permission checks against `/`; no publication or task returned |
| `GetTask` | Not implemented | gRPC Unimplemented after existing authentication/root read permission checks; no details returned |

Missing or invalid credentials are rejected before reaching the stubs; an
unauthorized caller can receive PermissionDenied instead of Unimplemented.
The three stubs have no gateway binding. Do not use them as feature probes
with retry loops or treat a generated SDK method as a supported operation.
Use native HTTP for resumable upload and GetTaskStatus for polling.

## Base URLs

### HTTP

- `http://<host>:8080`

### gRPC

- `<host>:50051`

## Authentication

Protected operations require the following bearer header (or gRPC metadata).
The File Engine's health, readiness and metrics probes are public; restrict
network exposure operationally:

```bash
Authorization: Bearer <JWT>
```

Claims:

- `sub` → user id
- `roles` → role list

Tenant membership is resolved **server-side** (not from JWT claims). Requests without tenant membership are denied.

See `docs/auth.md` for details.

## gRPC Methods (canonical)

### 1) CreateFolder

**Purpose**: Create a folder under a parent path (async). Returns a task ID.

**Request:**

```bash
curl -X POST http://<host>:8080/v1/folders \
  -H "Authorization: Bearer <JWT>" \
  -H "Content-Type: application/json" \
  -d '{
    "parentPath": "/tenants/123/projects/alpha",
    "folderName": "reports"
  }'
```

**Response:**

```json
{
  "taskId": "b3a2c8f1-7a93-4a4c-9f92-3c7c8c1a12f9",
  "status": "queued",
  "message": "Folder creation scheduled"
}
```

### 2) GetTaskStatus

**Purpose:** Poll async task status.

The File Engine requires the verified enqueue principal (subject and effective
actor), current membership in the task's persisted tenant, and the existing
root read ACL/RBAC check. There is no administrator or same-tenant override.
Missing IDs, unknown/legacy ownership, ownership mismatch and revoked membership
return the same gRPC `NOT_FOUND` / HTTP 404 response without task details.
Membership lookup failure also denies access. The Laravel proxy preserves the
engine response in caller-bound profiles. See [CL-090](capability-ledger.md)
for verification status. Old task records are not backfilled; mixed old/new
worker deployments can discard ownership and must be avoided. Drain old API
instances before relying on the new authorization boundary; an old API would
not enforce it. Rollback must not re-expose unprotected task polling.

**Response:**

```json
{
  "taskId": "tsk_01HRXKAF...",
  "status": "running",
  "progress": 0,
  "message": "task is running"
}
```

Progress is a coarse flag (0 for queued/running, 100 for terminal status), not a byte or time estimate.

### 3) ListObjects

**Purpose**: List immediate children under a prefix (read path; gRPC-only baseline).

**Request:**

```json
{
  "prefix": "/tenants/123/projects"
}
```

**Response:**

```json
{
  "items": [
    {
      "path": "/tenants/123/projects/report.txt",
      "size": 2,
      "isDir": false,
      "modifiedAt": "2026-02-15T12:00:00Z",
      "createdAt": "2026-02-15T12:00:00Z",
      "owner": "1000",
      "group": "1000"
    }
  ]
}
```

Notes:

- `modifiedAt`/`createdAt` and `owner`/`group` are best-effort and may be unset depending on the backend.
- Request path must be tenant-scoped (`/tenants/<tenant_id>/...`).
- File Engine applies final authz checks for reads: auth context present, server-side tenant membership allowed, and ACL/RBAC allows `list` on the path.

### 4) DownloadObject

**Purpose:** Stream file bytes for a tenant-scoped object path.

**Request:**

```json
{
  "path": "/tenants/123/projects/report.txt"
}
```

Notes:

- `DownloadObject` is gRPC server-streaming and enforces the same final tenant + ACL/RBAC checks as `ListObjects`, but with `read` permission.
- Non-tenant-scoped or unauthorized tenant paths are rejected with permission/validation errors.

## HTTP/JSON mapping

For baseline vs target-state route maturity with claim IDs, see [`docs/route-maturity-matrix.md`](route-maturity-matrix.md).

| Method and path | Dispatch | Success |
| --- | --- | --- |
| POST /v1/folders | Gateway | 200, queued task |
| GET /v1/tasks/{taskId} | Gateway | 200, owner-visible status |
| POST /v1/objects:upload?path=... | Native HTTP, raw bytes | 201 or 202 |
| GET /v1/objects:download?path=... | Native HTTP, raw bytes | 200 (check complete body) |
| POST /v1/uploads:initiate | Native HTTP, JSON path | 200, session fields |
| PUT /v1/uploads/{uploadId}:chunk?offset=... | Native HTTP, raw bytes | 202, no body |
| POST /v1/uploads/{uploadId}:complete | Native HTTP | 200 or 202 |
| GET /healthz | Native public probe | 200 |
| GET /readyz | Native public probe | 200 or 503 |
| GET /metrics | Native public probe | 200 |

Native routes are not protobuf transcoding. In particular, native upload JSON
uses snake_case response fields; gateway JSON uses protobuf JSON fields.
The registered legacy path `POST /v1/uploads/complete` is **not a supported
completion alias**: the current handler interprets `complete` as a session ID,
not the JSON body field `uploadId`. Use the canonical ID-in-path route; a 404
from the legacy route does not establish upload failure or publication.
Admin/control-plane routes are classified separately in the
[authorization inventory](api_storage_authz.md#authorization-inventory-cl-083).
See [client retry rules](client-sdks.md) and [status semantics](errors.md).

## Upload publication and staging cleanup

A clean scan describes the content. Resumable completion returns HTTP 200
with `status: completed` after publication and confirmed absence of the
active staging object. Normal direct uploads retain HTTP 201.

Direct upload, resumable completion, scan retry and quarantine restore return
**HTTP 202** if publication succeeded but staging deletion failed or absence
could not be verified. The destination is already available. Do not upload
the bytes again. The JSON response includes these string fields.

| Field | Meaning |
| --- | --- |
| `status` | `published_cleanup_pending` |
| `operation_id` | Opaque identifier for operator reconciliation |
| `path`, `checksum`, `scan_status`, `correlation_id` | Published object and request details |
| `upload_id`, `stage_path` | Additional fields for resumable completion |

Upload idempotency keys are scoped to the tenant of the authorized path
and the authenticated effective actor. Initiation has a separate namespace.
Direct upload and completion share the publication namespace. Reuse within
that scope requires the same normalized destination and, for completion,
the same upload ID. A direct upload cannot replay a completion. Different
tenants or actors can use the same key independently. Keep the original
identity across retries and use a fresh key for each new publication.

With the local publication journal, an authorized replay of the same direct
request or completion can retry retirement after a restart on the same volume.
Use the original actor, target, `X-Idempotency-Key` and, for resumable
completion, upload ID. The response carries the original publication result
and current cleanup status. Replays do not scan or publish again. A conflict
that requires reconciliation means publication is uncertain. Preserve both
objects and never submit the upload under a new key.

For local storage, admins can use `GET /admin/v1/upload-retirements` to
retrieve aggregate `count`, `bytes`, `oldest_seconds`, `uncertain` and
`exhausted`. An unavailable inventory returns HTTP 503. To request retirement
without uploading data, send `POST` to the same endpoint with JSON fields
`operation_id` and `path`. The caller also needs current tenant membership
and write permission on the target. HTTP 200 confirms retirement, 202 leaves
it pending, and 409 requires reconciliation. This does not retry scanning.

### Local publication reconciliation

Use `PATCH /admin/v1/upload-retirements` on the affected volume. All actions
require admin privileges, current tenant membership and write access to
the normalized destination. Supply a JSON object with `path` and `action`.
Omit `operation_id` for `inspect` and `inspect_stages`. Never supply a stage path.

| Action | Required evidence and effect |
| --- | --- |
| `inspect` | Return `operation_ids` for uncertain receipts at this exact path. An empty list does not establish publication. |
| `confirm` | Verify the clean receipt and exact stage and destination generations, sizes and digests. Record publication without removing either copy. |
| `close_unpublished` | Require a still-unclaimed write, an exact stage and an absent destination. Fence the writer and permanently close the receipt without releasing its key. |
| `retire_unpublished` | Request conditional stage removal only after closure. Holds, retention, policy drift and retry limits still apply. |
| `stage_usage` | Omit `operation_id`. Return [tenant and shared capacity totals](runbooks/malware-gate-operations.md#staging-capacity) without filenames or other tenant identities. |
| `inspect_stages` | List available local stage owners for this destination outside the publication journal. Busy, missing and unverifiable owners are omitted. |
| `abandon_stage` | Mark a verified pending local stage abandoned. Require exact stage ownership, no matching published head and no publication intent. A different destination generation is preserved. This permanently blocks retry and restore of that stage. |
| `rebind_stage_policy` | Bind a verified terminal stage to current effective policy after review. Requires the exact path and operation ID. Reject active holds, retention, drift, publication evidence or pending work. Returns `status: rebound` without deleting bytes. |

Stage inspection returns `stages` with `operation_id`, `state`, `size`,
`checksum`, `created_at`, `cleanup_attempts` and up to five `recent_attempts`
timestamps. An empty list cannot prove absence. Abandonment returns HTTP 200
with `operation_id` and `state: abandoned`. Only a subsequent eligible TTL
sweep can reclaim these bytes. See [local stage recovery](runbooks/malware-gate-operations.md#local-stage-recovery).

Publication decision responses contain `operation_id`, `resolution` (`confirmed` or
`closed_unpublished`) and `cleanup_pending`. HTTP 200 for a decision does
not imply deletion. A repeated decision returns the recorded outcome.
Pending unpublished cleanup returns 202. Use the existing POST retirement
for a confirmed publication. Invalid requests return 400, missing credentials
401, insufficient privileges 403 and unsupported or conflicting evidence
409. An unavailable pipeline or audit emitter returns 503.

S3 and GCS retain process-local replay without automatic cleanup retries.
The operation ID grants no access. Unary gRPC UploadObject reports publication
success and supplies `upload-status` and `operation-id` trailers when cleanup
is pending. See the [operator procedure](runbooks/malware-gate-operations.md#published-uploads-awaiting-cleanup).

### Resumable session lifetime

An unfinished session expires after 30 minutes without a successful nonempty
chunk. The first authorized completion seals its bytes and starts a fixed
30-minute retry window. A staging capacity, tenant byte quota or service rate
denial during admission returns HTTP 429 with `retryable: true`. Retry completion
on the same instance with the same actor, upload ID and idempotency key
(including an omitted key). Repeated denials do not extend the window.
Appending after sealing, changing the completion key or overlapping an active
completion returns 409 for the authorized owner. In-flight completion retains
its reservation until it exits. An expired unfinished session cannot publish.
Initiate again and resend from offset zero. Completed receipt replay is unchanged.

## Errors

See `docs/errors.md`.

## Caller identity for folder creation

The legacy `requestedBy` field is accepted for wire compatibility and ignored for authorization, queue attribution, audit identity and throttling. The File Engine obtains the actor from the validated access token. Laravel forwards that token unchanged outside explicitly enabled dev/test demo mode. `/login` is disabled in stage/prod. Task polling independently enforces persisted ownership and current tenant membership (see GetTaskStatus above).
