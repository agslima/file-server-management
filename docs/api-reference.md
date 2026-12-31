# File Engine API Reference (gRPC + HTTP)

## Overview

The File Engine exposes a **gRPC-first** API (source of truth). HTTP/JSON via gRPC-Gateway is baseline for `CreateFolder`, `GetTaskStatus`, and the upload lifecycle routes (`Initiate -> Upload chunk -> Complete`).
Create-folder and async mutation flows return a **Task ID** you can poll. The upload lifecycle is session-based (`upload_id`) with deterministic complete/idempotency semantics.

Route maturity and claim mapping: [`docs/route-maturity-matrix.md`](route-maturity-matrix.md).

**Core domains:**

- Filesystem commands: create folders and upload lifecycle (`Initiate -> Upload chunk -> Complete`) are baseline-validated
- Tasks: async status (`queued/running/success/failed/quarantined`)
- Authorization: enforced at the **File Engine boundary** using **JWT → AuthContext** + **tenant membership** + **RBAC + path-based ACL (with inheritance)**

**Service communication:**

- Client → API: gRPC or HTTP/JSON
- API → Redis: enqueue tasks
- Worker → Storage backend: execute filesystem/object operations
- Postgres (optional): persist ACL rules (and task status if enabled)

## Baseline support (validated)

- `CreateFolder` (gRPC + HTTP/JSON) → async task enqueued
- `GetTaskStatus` (gRPC + HTTP/JSON) → task status polling
- `ListObjects` (gRPC-only) → list results + size/timestamps/ownership metadata
- `DownloadObject` (gRPC streaming) → read path with tenant + ACL/RBAC final gate
- `InitiateUpload` (`POST /v1/uploads:initiate`) → resumable session start (`upload_id`, `upload_url`)
- `Upload chunk` (`PUT /v1/uploads/{uploadId}:chunk`) → append bytes at explicit offset
- `CompleteUpload` (`POST /v1/uploads/{uploadId}:complete`) → deterministic clean/dirty completion with idempotent replay support

## Base URLs

### HTTP

- `http://<host>:8080`

### gRPC

- `<host>:50051`

## Authentication

All endpoints require:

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
    "folderName": "reports",
    "requestedBy": "user-42"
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
worker deployments can discard ownership and must be avoided. Drain old API\ninstances before relying on the new authorization boundary; an old API would\nnot enforce it. Rollback must not re-expose unprotected task polling.

**Response:**

```json
{
  "taskId": "tsk_01HRXKAF...",
  "status": "running",
  "progress": 35,
  "message": "Moving object to final destination"
}
```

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

Baseline routes:

- `POST /v1/folders` → `CreateFolder`
- `GET /v1/tasks/{taskId}` → `GetTaskStatus`
- `POST /v1/uploads:initiate` → `InitiateUpload`
- `PUT /v1/uploads/{uploadId}:chunk` → Upload chunk
- `POST /v1/uploads/{uploadId}:complete` → `CompleteUpload`
- `GET /healthz` → health probe
- `GET /readyz` → dependency readiness probe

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

The legacy `requestedBy` field is accepted for wire compatibility and ignored for authorization, queue attribution, audit identity and throttling. The File Engine obtains the actor from the validated access token. Laravel forwards that token unchanged outside explicitly enabled dev/test demo mode. `/login` is disabled in stage/prod. Task polling ownership is not covered by this change.
