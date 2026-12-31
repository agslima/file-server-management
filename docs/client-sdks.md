# Client SDKs (Thin)

## Gateway dispatch

Use POST /v1/folders and GET /v1/tasks/{task_id} with a bearer token.
Send one task ID path segment and the actual HTTP method. A 404 or 405 on
an unknown binding calls for checking the route and verb before retrying.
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
- Retry only temporary/retryable failures: `apiErr.Temporary()`
- Use helper wrapper: `DoWithRetry(ctx, op, RetryOptions{...})`

Recommended default retry profile:

- max attempts: 3
- base delay: 200ms
- max delay: 2s
- retry only when `apiErr.Temporary()` is true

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

Recommended consumer retry policy:

- retry only when `$e->isRetryable()` is true
- use bounded retries (3 attempts) with exponential backoff (e.g., 200ms, 400ms, 800ms)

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

Use an individual access token for protected Laravel operations outside isolated demo mode. Omit the legacy `requestedBy` field when creating folders; the File Engine derives the effective actor from the verified token. Task ownership checks remain separate.
