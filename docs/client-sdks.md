# Client SDKs (Thin)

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
using the authorized destination. A stage marked abandoned cannot be retried
or restored. A cleanup decision is never a successful upload response.

For `POST /objects/restore` through the backend, supply a File Engine admin
bearer token and the object's `path`. You can omit the legacy `forceReprocess`
field (`force_reprocess` on the File Engine admin endpoint). If a fresh scan
does not return a clean verdict, the object stays quarantined and the endpoint
returns HTTP 409. Investigate the scan result before retrying. Changing the
flag cannot override the verdict.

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
