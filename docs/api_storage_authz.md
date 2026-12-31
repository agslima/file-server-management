# API Storage + Automatic Authorization Enforcement

This increment wires the **same storage backend** (Local / S3 / GCS) into the API layer and enforces **RBAC + Path ACL** automatically for every gRPC call.

## Architecture

- JWT -> `auth.AuthContext` (user + roles)
- gRPC interceptor enforces method -> permission mapping and extracts the target path from each request
- Storage operations use `storage.Storage` (same factory config as the worker)

## Authorization inventory (CL-083)

The File Engine classifies each direct HTTP registration in `HTTPServer.directRoutes`.
The class is a registration requirement. The named handlers retain responsibility
for authentication, resource decisions, audit and response envelopes.

| Direct HTTP class | Registered paths | Enforcement |
| --- | --- | --- |
| Public | `/healthz`, `/readyz`, `/metrics` | Explicit allowlist. Deployment controls still determine network exposure. |
| Tenant | `/v1/objects:download`, `/v1/objects:upload`, `/v1/uploads:initiate`, `/v1/uploads/` (chunk and complete), `/v1/uploads/complete` | Bearer, resolved tenant membership and path read or write permission. Session requests resolve the stored target. |
| Admin | All current `/admin/v1/` registrations, `/admin/tenants/`, `/v1/objects:move`, `/v1/objects:delete` | Handler requires admin or iam-admin. The URL prefix does not grant privileges. |

For `/admin/v1/upload-retirements`, GET lists the backlog and POST retries retirement.
PATCH performs [local reconciliation](api-reference.md#local-publication-reconciliation).
Every PATCH action also requires a configured audit emitter, a verified actor,
current tenant membership and write permission on the normalized destination.
An operation ID never grants access.

See the [generated endpoint list](generated/endpoint-inventory.md) for the
individual patterns. Unclassified direct registrations fail during router
construction. Only the following two explicit gateway bindings pass through
bearer middleware to the corresponding gRPC checks.

| RPC | Scope | Permission | Gateway |
| --- | --- | --- | --- |
| CreateFolder | Tenant | Write | POST /v1/folders |
| ListObjects | Tenant | List | None |
| DownloadObject | Tenant, server stream | Read | None |
| UploadObject | Tenant | Write | None |
| GetTaskStatus | Authenticated, root ACL/RBAC, persisted owner + current tenant membership | Read | GET /v1/tasks/{task_id} |
| GetTask | Authenticated, unimplemented | Read | None |
| InitiateUpload, CompleteUpload | Authenticated, unimplemented | Write | None |

Task status disclosure additionally requires the handler-level owner and membership check (CL-090). Direct HTTP uploads are separate
from the unimplemented RPCs. Missing identity returns Unauthenticated. An
authenticated call reaching either authorization interceptor without a valid
policy for that dispatch type returns PermissionDenied before the handler.
An RPC absent from the registered service may instead be rejected by gRPC
itself as Unimplemented.

When adding a route, update the declaration and denial fixtures together.
For protobuf changes, regenerate artifacts, review the permission and path
extractor, and explicitly approve any new gateway binding. Client streaming
requires a separate authorization design.

## Path extraction

`internal/authz/path_extract.go` extracts the target path from request messages and normalizes it.

## HTTP behavior

- REST endpoints are served via grpc-gateway for non-streaming calls
- Download is exposed as a raw HTTP endpoint at:
  - `GET /v1/objects:download?path=/...`
  - Requires a verified bearer and a canonical path under `/tenants/<tenant_id>`.
  - The File Engine checks server-side membership for the verified user before evaluating ACL/RBAC `read` permission on that same path. A viewer role alone cannot grant membership.
  - Missing or invalid credentials return 401. Invalid tenant paths return 400. Membership or access denial returns 403. An absent or failing membership resolver returns 503. These failures occur before storage opens the object.

## Download audit contract (CL-022)

HTTP and gRPC use the same download event names. Group by correlation ID and
transport. The ID is a tracing hint and cannot establish identity or membership.

| Event | Result | Meaning |
| --- | --- | --- |
| `object.read` | `attempt` | Authorized, about to open storage |
| `object.download.denied` | `denied` | Authentication, path or permission check rejected the request |
| `object.download.failed` | `failed` | Resolver, open, transfer, cancellation or integrity failure |
| `object.download` | `success` | Server finished streaming and any applicable integrity check passed |

Only completed downloads contribute to the existing download-based last-read
query. Consumers of the previous gRPC `object.read` success label should use
`object.download` for completion. A failed transfer may have sent some bytes.
A server completion cannot prove client receipt or checksum availability.

The emitter records the verified actor when available. It attaches tenant_id
only after authorization. A SHA-256 reference to the canonical path, when
available, supports correlation without writing raw paths to download events.
It is a resource identifier, not a content digest or a confidentiality guarantee.
Reason codes exclude raw storage errors and credentials.

Emission is synchronous with a bounded context independent of client cancellation.
The existing emitter cannot acknowledge durable persistence to the caller.
A sink outage or process crash can lose records. E1.2 covers emission and
healthy PostgreSQL persistence. It does not establish full INV-AUDIT durability.

## Generate code

Edit `file-engine/api/proto/fileengine.proto` and synchronize its mirror in
`file-engine/proto/`. From the repository root, run the same Docker generator
used by CI and verify the schema and wire contracts.

```bash
cd file-engine
make proto
go test ./api/proto
```

`make proto` calls `scripts/generate_grpc_docker.sh`. The shared command in
`scripts/generate_grpc.sh` compiles only `fileengine.proto`. Annotation files
are imports. Go messages, gRPC stubs and gateway bindings go to `pkg/generated/`.
The OpenAPI description goes to `api/openapi/fileengine.swagger.json`.
Review and commit regenerated outputs with the schema. For a native run,
use `./scripts/generate_grpc.sh` with protoc 31.1, the standard protobuf
includes and the four plugin versions in `build/docker/protoc-gen.Dockerfile`.

## Example curl

```bash
curl "http://localhost:8080/v1/objects?prefix=/tenants/1" -H "Authorization: Bearer <JWT>"
curl -X POST "http://localhost:8080/v1/objects:upload" -H "Authorization: Bearer <JWT>" -H "Content-Type: application/json" -d '{"path":"/tenants/1/a.txt","content":"aGVsbG8="}'
curl "http://localhost:8080/v1/objects:download?path=/tenants/1/a.txt" -H "Authorization: Bearer <JWT>"
```
