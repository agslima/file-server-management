# Platform Architecture — Server File Manager (Laravel + Go)

[//]: # (owner: Platform Engineering)
[//]: # (review_cadence: Quarterly)
[//]: # (last_reviewed: 2026-10-02)


This document describes the platform-level architecture: components, trust boundaries, data flows, and operational characteristics.
<!--
Baseline onboarding is `./file-engine/scripts/dev.sh`; repository-root `docker-compose.yml` is the canonical compose entry point. See `docs/setup.md` for canonical paths.
-->
---

## Goals

- Provide a **web-based file explorer** over a real filesystem (SMB/NFS/SFTP/local)
- Enforce **centralized access control** for reads and mutations
- Ensure **auditability** of every action (who/what/when/where)
- Gate uploads with **malware scanning** before final commit
- Support **asynchronous operations** for reliability and API responsiveness
- Maintain strong **path safety** (anti-traversal, canonicalization, root constraints)

---

## Non-goals (initially)

- Full file versioning and diffing
- End-user sharing links / external collaboration
- Full content indexing / search (future add-on)
- Native desktop clients (web-first)

---

## Core Components

### 1) Frontend (React / Next.js)
**Responsibilities**
- Render folder tree, listing, and breadcrumbs
- Initiate folder creation and upload requests
- Display job/status updates (polling initially; WebSockets optional)

**Security**
- Uses short-lived access tokens (JWT/OAuth)
- Never sends raw filesystem paths without server-issued context (target state)

---

### 2) API / Orchestrator (Laravel)
**Responsibilities**
- Authentication (JWT/OAuth2; optional LDAP/AD integration)
- Business intent validation (naming conventions, size/type limits, UX policy)
- Job creation and status tracking
- Audit log persistence (immutable append-only design goal)
- Service-to-service calls or queue publishing to File Engine

**Trust Boundary**
- Laravel validates **business intent** (naming conventions, UX policy) but is **not** the final authorization gate.
- File Engine is the **final authorization boundary** for tenant membership + RBAC/ACL and safe-path execution.

---

### 3) File Engine (Go)
**Responsibilities**
- Perform filesystem operations safely and efficiently:
  - list directory contents
  - create folder
  - move/commit scanned uploads
  - rename/move/delete (controlled; roadmap)
- Enforce *execution safety*:
  - canonicalize paths
  - root-jail constraints (deny escaping allowed roots)
  - safe file mode/permissions (where applicable)
- Consume async jobs from queue or accept synchronous RPC requests

**Trust Boundary**
- Go does not trust user input or client-provided tenant scope.
- Go enforces tenant membership + RBAC/ACL **before** executing or enqueueing mutations.
- Go only trusts **signed/scoped requests** from Laravel (target state: mTLS + scoped token).

---

### 4) Database (PostgreSQL)
**Stores**
- Users, roles, groups
- Folder/path permissions
- Jobs and job states (async operations)
- Audit logs (append-only goal; retention policy required)

---

### 5) Queue (Redis)
**Used for**
- Async folder creation
- Upload finalization after scanning
- Potentially long-running operations (compression, archive extraction, sync)

**Required behaviors**
- Retry policy with capped attempts
- Dead-letter queue (DLQ) or quarantine topic
- Idempotency key handling

---

### 6) Temporary Upload Storage (S3/MinIO or hardened staging)
**Used for**
- Receiving large uploads without blocking API
- Standardizing the malware scanning gate before final commit

---

### 7) Malware Scanning (ClamAV)
**Used for**
- Scanning staged uploads before moving into final filesystem location
- Producing a scan verdict: `CLEAN | INFECTED | ERROR`

**Operational requirements**
- timeouts & max file size scanning policy
- concurrency limits
- quarantine storage for infected files (recommended)

---

## Primary Data Flows

### A) Authentication & Authorization
1. User authenticates via Laravel (JWT/OAuth2).
2. Frontend receives token + user context.
3. Laravel validates business intent (policy, naming, UX constraints).
4. File Engine performs **final** authorization (tenant membership + RBAC/ACL) at execution boundary.

---

### B) Directory listing (read path)
1. Frontend requests a directory listing.
2. Laravel validates business intent (policy constraints).
3. Laravel calls Go File Engine for listing (RPC) **or** uses a job if listing can be heavy.
4. Go canonicalizes the path, enforces tenant membership + RBAC/ACL, and lists contents.
5. Laravel returns results and writes optional access logs.

---

### C) Folder creation (async mutation)
1. Frontend calls `POST /v1/folders` with `parent` + `folderName`.
2. Laravel validates:
   - naming convention (regex)
   - request shape and UX policy
3. Laravel creates a `job` record (`PENDING`) and publishes a message to the queue with:
   - jobId
   - canonical parent reference (recommended: server-issued path token)
   - folderName
   - idempotency key
4. Go consumes the job:
   - resolves server-issued reference
   - canonicalizes path + tenant boundary
   - enforces tenant membership + RBAC/ACL
   - executes folder creation
   - reports status back (DB update or callback)
5. Laravel marks job `SUCCEEDED` or `FAILED` and writes audit log.
6. Frontend polls job status (or gets push notification).

---

### D) Secure upload (staged → scanned → committed)
1. Frontend requests an upload session:
   - Laravel validates business intent and request policy
   - Laravel returns pre-signed URL (S3/MinIO) or upload token
2. Frontend uploads file to staging (not final filesystem).
3. A scan job starts:
   - ClamAV scans staged file
   - verdict is recorded (`CLEAN/INFECTED/ERROR`)
4. If `CLEAN`:
   - Laravel publishes a “commit upload” job to Go
   - Go enforces tenant membership + RBAC/ACL, then moves the staged object into final filesystem path
   - Laravel writes audit log + marks job `SUCCEEDED`
5. If `INFECTED`:
   - file is quarantined (recommended)
   - job state becomes `QUARANTINED`
   - incident/audit events are generated

---

## Security Model

### Core principles
- **Zero Trust for paths:** never trust user-supplied paths directly.
- **Least privilege:** service accounts have minimal access.
- **Defense-in-depth:** Laravel validates intent; Go enforces final authz + safe execution.

### Required controls (target state)
- mTLS between Laravel ↔ Go
- Scoped service tokens with audience + expiry
- Centralized allowlist for:
  - root directories
  - file extensions/MIME types
  - max sizes and rate limits
- Path canonicalization and root-jail enforcement in Go
- Malware scanning gate before commit
- Immutable audit logs + retention policies

---

## Operational Characteristics (requirements)

### Observability
- Correlation IDs across all services
- Structured logs (JSON)
- Metrics:
  - job queue depth
  - scan duration
  - commit latency
  - error rates per operation
- Tracing (OpenTelemetry recommended)

### Reliability
- Idempotency for all mutations
- Retries with backoff
- DLQ for poisoned jobs
- Timeouts and circuit breakers

### Scaling
- Horizontal scaling for:
  - Laravel API
  - Go workers
  - scanning pool
- Concurrency caps per filesystem share/path to avoid overload

---

## Open Decisions / TODO (must be finalized via ADRs)

- Redis vs Kafka as primary queue
- REST vs gRPC between Laravel ↔ Go
- Path tokenization scheme (server-issued references)
- Filesystem credential model (single service user vs impersonation)
- Audit retention/partition strategy
