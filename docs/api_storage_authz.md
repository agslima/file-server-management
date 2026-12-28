# API Storage + Automatic Authorization Enforcement

This increment wires the **same storage backend** (Local / S3 / GCS) into the API layer and enforces **RBAC + Path ACL** automatically for every gRPC call.

## Architecture

- JWT -> `auth.AuthContext` (user + roles)
- gRPC interceptor enforces method -> permission mapping and extracts the target path from each request
- Storage operations use `storage.Storage` (same factory config as the worker)

## Enforced Permissions

Mapping lives in `internal/authz/method_map.go`.

Example:

- `ListObjects` -> `list`
- `UploadObject` -> `write`
- `DownloadObject` -> `read`
- `CreateFolder` -> `write`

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
