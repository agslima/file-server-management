# Client SDKs (Thin)

## Gateway dispatch

Use POST /v1/folders and GET /v1/tasks/{task_id} with a bearer token.
These are the only gateway bindings. See the [supported operation table](api-reference.md#supported-operation-discovery) for native routes and unsupported RPCs.
Send the actual HTTP method. Keep each gateway path parameter, including
the task ID, within one segment. Encoded slashes (`%2F` or `%2f`) in the
path return 404. For a 404 or 405 on an unknown binding, check the route
and verb before retrying.
See the [File Engine route inventory](api_storage_authz.md#authorization-inventory-cl-083).

## Direct HTTP download callers

For `GET /v1/objects:download?path=/tenants/acme/docs/report`, use a bearer
whose verified user belongs to `acme` and has read permission. A tenant header
cannot supply membership. Check the HTTP status before saving any bytes.
The direct route returns plain-text errors. Correct the path on 400, refresh
credentials on 401, and check the membership mapping and ACL on 403.
On 503, use bounded backoff and report persistent resolver failures with
the response's `X-Request-Id`. Do not retry with a broader credential.
Check for read errors through the end of the body even after a 200 response.
Discard incomplete downloads if streaming fails or the server returns 500.

For incident review, retain the download request ID with the final client
outcome. A server-side completion event cannot confirm that the client saved
the whole response. See the [audit contract](api_storage_authz.md#download-audit-contract-cl-022).

## Go thin client (`file-engine/client`)

Provides minimal external-consumer helpers for:

- HTTP: readiness + upload lifecycle.
- gRPC: create-folder + task-status methods.

Key files:

- `file-engine/client/http_client.go`
- `file-engine/client/grpc_client.go`
- `file-engine/examples/client/go_http_example.go`

### Typed errors + retry ergonomics (Go)

The HTTP client now returns a typed `*client.APIError` for non-2xx responses.

- Parse safely: `apiErr, ok := client.AsAPIError(err)`
- `APIError.Temporary()` classifies errors, not operation safety.
- `DoWithRetry(ctx, op, RetryOptions{...})` may also retry non-API errors (including ambiguous transport failures). Use it only for reads or independently established safe replays.
- The thin Go upload helpers do not accept an idempotency key; do not wrap their mutations in automatic retries. Use a native HTTP request carrying the key when explicit replay is required.

Default for safe operations: at most three attempts, exponential backoff from
200 ms to 2 s, bounded by a context deadline. Stop on authorization or contract
errors; no automatic credential widening.

## PHP thin client wrapper (backend)

Backend uses a dedicated thin HTTP wrapper for engine calls:

- `backend/app/Clients/FileEngineClient.php`
- consumed by `backend/app/Services/FileEngineService.php`

### Typed errors + retry guidance (PHP)

`FileEngineClient` exposes strict variants (`postOrThrow`, `getOrThrow`, `putRawOrThrow`) that raise `App\Clients\FileEngineException` with:

- `status`
- `codeValue`
- `reason`
- `retryable`

The PHP retryability flag is advisory too: apply the operation rules below
before choosing a bounded retry. Laravel forwards initiation and completion
keys when supplied; its chunk request uses an offset, not a replay key.

## Operation-specific replay rules

| Operation | Retry / reconciliation contract |
| --- | --- |
| Readiness, ListObjects, GetTaskStatus | Bounded read retries on transient errors; 401/403/404 need identity, route or resource resolution |
| DownloadObject / native download | Restart the entire read into a fresh temporary file on a transient failure; discard partial data |
| CreateFolder (gateway or gRPC) | No accepted enqueue idempotency key. Never blindly retry after ambiguous failure; reconcile the original task or destination |
| Native upload initiation | Supply a stable X-Idempotency-Key for explicit same-actor, same-target, same-instance replay while the session exists |
| Native upload chunk | Offset must match current session length; duplicate offset can return 409. No chunk retry key or public offset query is promised; reconcile rather than guessing |
| Native upload completion | Use unchanged actor, session ID and completion key; use the documented bounded session window and receipt rules |
| Native direct upload / gRPC UploadObject | Explicit publication key (HTTP X-Idempotency-Key / gRPC x-idempotency-key metadata); same actor and normalized target. Do not replay with different bytes or rotate the key to bypass uncertainty. |
| Move, delete, restore or unknown/Unimplemented RPC | No generic replay guarantee; no automatic mutation retry |

Retry keys are optional, not authorization credentials. Initiation and
publication have separate namespaces; direct upload and completion share
the publication namespace but cannot replay each other. Durability differs
by storage backend. See [publication and cleanup](api-reference.md#upload-publication-and-staging-cleanup).
A 409 calls for reconciliation; 424 means a dependency/pipeline failure and
does not establish that a write is safe to repeat. Inspect the result before
retrying. A 202 cleanup-pending response is a successful publication.

## Upload and quarantine restore compatibility

Existing upload clients can keep using the same initiate, chunk and complete
requests. Continue using the same `X-Idempotency-Key` when retrying a request
that supplied one.

For resumable completion, check `UploadCompleteResponse.Status` in Go even
when `CompleteUpload` returns a nil error. HTTP 200 with `completed` confirms
both publication and staging cleanup. HTTP 202 with
`published_cleanup_pending` means the destination is already available.
Save `OperationID` (JSON `operation_id`) for reconciliation and do not
upload the bytes again. Direct upload can return the same 202 response
instead of its usual 201.

When replaying a keyed completion, keep the original actor, upload ID and
key. Follow the [cleanup procedure](runbooks/malware-gate-operations.md#published-uploads-awaiting-cleanup)
if the operation remains pending.

If a publication replay returns 409, retain the target, upload ID and
operation ID when available. Stop automated retries and ask the operator
to [reconcile the receipt](runbooks/malware-gate-operations.md#reconcile-an-uncertain-local-publication).
Never rotate keys to force a new write. A closed receipt cannot be replayed
as a successful upload.

On a staging quota denial (HTTP 429), back off and check capacity with
the operator. A rejected chunk leaves its offset unchanged. A failed
completion may have consumed the session. Check the upload outcome
before starting another session.

If the owning process is lost during scanning, an operator can
[inspect local stages](runbooks/malware-gate-operations.md#local-stage-recovery)
using the authorized destination. After an approved policy change, administrators can use `rebind_stage_policy` on a verified terminal stage. Never retry a blocked rebind automatically. A stage marked abandoned cannot be retried
or restored. A cleanup decision is never a successful upload response.

For `POST /objects/restore` through the backend, supply a File Engine admin
bearer token and the object's `path`. You can omit the legacy `forceReprocess`
field (`force_reprocess` on the File Engine admin endpoint). If a fresh scan
does not return a clean verdict, the object stays quarantined and the endpoint
returns HTTP 409. Investigate the scan result before retrying. Changing the
flag cannot override the verdict.

### Retrying resumable completion

Keep a local copy and use a stable completion key. After a retryable 429,
back off and repeat completion with unchanged credentials for the same actor,
session and key on the original instance. Do not append to a sealed session.
After expiry or process loss, check for an existing publication before
restarting. See [session lifetime](api-reference.md#resumable-session-lifetime).

## Live supported-operation contract

Run `./scripts/e2e/run_oidc_profile.sh` from the repository root on an isolated
Docker Compose runner with the repository Go toolchain and default fixture ports.
It compiles a build-tagged Go client fixture, starts the real engine and worker,
then exercises all eight proto RPCs, both gateway bindings, native resumable
and download paths, legacy completion rejection, and keyed replay. The three
unsupported RPCs must return Unimplemented for the authorized fixture principal
and Unauthenticated for missing/invalid tokens. Existing OIDC acceptance also
checks Laravel forwarding, forged legacy identity and task ownership.
See [CL-091](capability-ledger.md) for evidence. No deployment or multi-backend guarantee is implied.

### Bounded assurance argument (R3/L4)

Invariants: operation discovery must not create an authorization or mutation
path (INV-AUTHZ, INV-TENANT); a caller must not mistake an unsupported method,
a chunk conflict, or an already-published operation for a fresh safe write
(INV-LIFECYCLE, INV-MUTATION).

- Partition the current descriptor into five implemented and three stub methods.
  The stub handlers return a nil response and Unimplemented after middleware;
  authentication failures precede the stub. The runtime fixture traverses the
  finite 3-method × 3-credential-state matrix (missing, invalid, authorized).
  Supplying a real session/task ID cannot turn a stub into an operation; native
  completion afterward establishes that the session was not consumed.
- Only CreateFolder and GetTaskStatus have HTTP annotations and method-specific
  gateway registrations; CL-083 guards route classification. A wrong method
  or unbound route cannot fall through to an RPC. The legacy completion alias
  is explicitly excluded and tested against an actual session.
- Replay is not a property of the error code. A keyed initiation repeats the
  same session; a keyed completion repeats the same publication result. The
  duplicate-offset counterexample is rejected; unkeyed thin mutations are
  executed once. A new key or blind retry after an ambiguous enqueue is not
  permitted by the client guidance. Existing CL-047/CL-080–CL-082 checks
  remain the authority for broader publication and recovery semantics.

Assumptions: current descriptor and route registrations, isolated Compose,
local storage, stub scanner, one API instance, verified dev fixture principal,
no crash/replacement or concurrent replay. This is bounded implementation
conformance, not a proof of all authorization decisions, actual malware
scanning, distributed exactly-once execution, or production readiness.

## Compatibility tests

Golden compatibility fixtures for stable public response contracts live in:

- `file-engine/internal/server/testdata/compat/`

Coverage includes:

- upload lifecycle (`initiate`, `complete`)
- readiness endpoint (`/readyz`)
- authz deny envelope
- upload throttling envelope
- governance retention block response

Compatibility check command:

```bash
./scripts/check-api-compatibility.sh
```

### Caller identity

Use an individual access token for protected Laravel operations outside isolated demo mode. Omit the legacy `requestedBy` field when creating folders; the File Engine derives the effective actor from the verified token. Task status is independently owner-bound. The legacy native completion URL is not supported; use the session ID in the canonical URL. The legacy forceReprocess flag cannot bypass fresh scan requirements.
