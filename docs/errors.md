# Errors & Status Codes

Interpret status by operation and transport. Native download errors are plain
text; native upload errors use a structured envelope; gateway errors follow
gRPC status mapping. Laravel may also reject requests before forwarding.
A retryable error does not make a mutation safe to repeat. See
[operation-specific replay rules](client-sdks.md#operation-specific-replay-rules).

## HTTP status codes

| HTTP Code | Meaning | Typical causes |
| ---: | --- | --- |
| 200 | OK | Gateway enqueue/poll, native upload initiation or completed publication |
| 201 | Created | Native direct upload published |
| 202 | Accepted | Chunk accepted, or upload published with cleanup pending (inspect status) |
| 400 | Bad Request | Invalid JSON, fields, path or offset |
| 401 | Unauthorized | Missing/invalid JWT |
| 403 | Forbidden | Tenant, ACL/RBAC denial or malware blocked |
| 404 | Not Found | Unknown route or absent/hidden task or session; legacy completion alias |
| 405 | Method Not Allowed | Wrong verb for a registered method-specific route |
| 409 | Conflict | Offset mismatch, incompatible replay, sealed session, publication reconciliation |
| 413 | Payload Too Large | Proxy/control-plane payload limit |
| 422 | Unprocessable Entity | Laravel validation |
| 424 | Failed Dependency | Native upload pipeline failure; inspect the outcome |
| 429 | Too Many Requests | Rate/capacity limits; bounded safe replay only |
| 500 | Internal Server Error | Unexpected server error |
| 503 | Service Unavailable | Unavailable pipeline/dependency or readiness failure |

## gRPC status mapping

The HTTP column is the conventional gateway mapping, not a promise of an HTTP
route for every RPC or that native handlers share these mappings.

| gRPC Code | HTTP | Meaning |
| --- | ---: | --- |
| Unauthenticated | 401 | Missing/invalid auth |
| PermissionDenied | 403 | Access denied |
| InvalidArgument | 400 | Validation error |
| NotFound | 404 | Missing or hidden resource |
| AlreadyExists | 409 | Conflict |
| ResourceExhausted | 429 | Limits exhausted |
| FailedPrecondition | 400 | Preconditions or unary upload pipeline failure |
| Unimplemented | 501 | Unsupported RPC; the three current stubs have no HTTP binding |
| Internal | 500 | Server error |
| Unavailable | 503 | Dependency outage |

For streamed downloads check final status and discard incomplete bytes.
