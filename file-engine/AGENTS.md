# Agents.md — File Engine Working Guide

Scope: this file applies to everything under `file-engine/`.

## Instruction precedence

- The repository-root `AGENTS.md` applies to all File Engine work.
- This nearest scoped guide (`file-engine/AGENTS.md`) adds Go/File Engine-specific rules and takes precedence only for subsystem-specific instruction conflicts.
- The Capability Ledger is authoritative for implementation status and claim validation; `docs/setup.md` is authoritative for local setup commands.
- Scoped guidance must not weaken repository-wide security or architectural invariants.

## Purpose

`file-engine` is the Go data-plane for async, policy-enforced filesystem operations.
It is expected to provide:

- API boundary (gRPC-first with HTTP/JSON gateway support)
- task enqueueing + worker execution
- storage backend abstraction (local/S3/GCS)
- strong auth/authz enforcement at execution boundary
- observable task lifecycle and correlation

## Ground Truth & Current Baseline

Before making changes, treat these as source-of-truth checks:

1. Canonical proto mirror must stay synchronized:
   - `api/proto/fileengine.proto`
   - `proto/fileengine.proto`
2. Baseline checks must pass:
   - `go test ./internal/config ./internal/logger ./internal/app/tasks -v`
3. Integration baseline must pass:
   - `go test ./tests/integration -run TestAsyncCreateFolderFlow -v`
4. Preferred local guardrail script:
   - `./scripts/dev.sh`
5. Upload contract/security changes must keep lifecycle and compatibility checks green:
   - `go test ./internal/server -run "TestUploadLifecycleEndpointsCleanAndDirty|TestUploadChunkAndCompleteRequireAuthorization|TestCompatibilityUploadLifecycleGolden" -v`

The Capability Ledger (`docs/capability-ledger.md`) is the sole authority for current implementation maturity, claim status, and runnable validation. Do not infer that every numbered claim is fully implemented or continuously exercised: partial and target-state items, plus each claim's CI/manual cadence, are documented there.

## Required Workflow for Changes

From repo root:

```bash
cd file-engine
```

After edits, always run:

```bash
go test ./internal/config ./internal/logger ./internal/app/tasks -v
go test ./tests/integration -run TestAsyncCreateFolderFlow -v
```

Then run claim-focused checks for the touched area from `docs/capability-ledger.md` (for example, upload lifecycle/compatibility tests when changing upload handlers or API envelopes).

If proto or API contract changes:

```bash
cmp api/proto/fileengine.proto proto/fileengine.proto
# If changed, sync mirror and regenerate artifacts according to project scripts.
```

If storage/auth/authz behavior changes, add/adjust tests in:

- `internal/auth/*_test.go`
- `tests/integration/*`
- relevant package tests (e.g., filesystem/storage adapters)

## Coding Conventions

### Go standards

- Run `gofmt` on touched files.
- Keep imports minimal; remove unused imports.
- Return and wrap errors with useful context.
- Prefer small, explicit interfaces where behavior is shared.
- Avoid duplicating near-identical types across packages.

### Package boundaries

- Keep domain logic in `internal/app` and `internal/services` areas.
- Keep adapter details in `internal/adapters/*`.
- Keep transport concerns in `internal/delivery/*` and server wrappers.
- Worker execution belongs in `internal/app/tasks`. Keep Redis queue details in `internal/adapters/queue/redisq`.

### API contract discipline

- Do not silently drift endpoint names/fields away from proto and documented API references.
- If request/response payloads change, update docs and generated artifacts in the same PR where possible.

## Security & Governance Expectations

- Treat File Engine as final authorization boundary.
- Enforce deny-by-default behavior when authz data is missing/ambiguous.
- Preserve safe-path normalization and tenant namespace constraints.
- Keep correlation IDs propagated across request -> task -> worker logs.
- Avoid introducing bypasses that allow direct client-controlled tenant scoping.


### Adversarial Review Focus

When reviewing changes within the File Engine, prioritize the following risks:

**Filesystem and storage security**
- Path traversal, symlink attacks, and namespace escapes.
- Tenant boundary violations.
- Unsafe file creation, deletion, rename, and overwrite operations.
- Race conditions between validation and filesystem mutation.
- Unsafe storage adapter behavior.

**Authentication and authorization**
- Missing or incorrectly applied authorization checks.
- Client-controlled tenant or actor identifiers.
- Privilege escalation and identity normalization errors.
- Authorization bypasses during asynchronous execution.

**Upload lifecycle**
- Quarantine and malware scanning bypasses.
- Invalid or inconsistent upload state transitions.
- Duplicate completion and replay behavior.
- Partial uploads, expiration, and interrupted processing.
- Unsafe promotion of staged files.

**Worker reliability**
- Duplicate task execution and idempotency.
- Retry behavior and failure recovery.
- Concurrent filesystem mutations.
- Task state consistency and error propagation.
- Missing audit events and correlation context.

**API and contract integrity**
- Protobuf mirror synchronization.
- Generated gateway artifact consistency.
- HTTP/JSON and gRPC compatibility.
- Request validation and error semantics.

**Performance**
- Memory allocation and buffering in streaming operations.
- Unbounded concurrency and resource consumption.
- Storage and database bottlenecks.
- Queue processing latency.

Prioritize security and correctness over micro-optimizations.
Never weaken authorization, isolation, or filesystem safety to improve performance.

## Storage & Worker Notes

- Local storage path behavior depends on `FILE_BASE_ROOT`.
- Redis queue behavior depends on `REDIS_ADDR`.
- Backends are selected through `STORAGE_BACKEND` (`local`, `s3`, `gcs`) plus backend-specific env vars.
- New task types should include:
  - deterministic payload schema,
  - explicit status transitions,
  - failure semantics,
  - audit/event hooks where applicable.

## Verification workflow

For File Engine changes, start at the [Verification Strategy](../docs/verification/README.md). Apply its [risk profiles](../docs/verification/risk-profiles.md), [Gauntlet](../docs/verification/gauntlet.md), [adversarial-review policy](../docs/verification/adversarial-review.md), and [multi-agent workflow](../docs/verification/agent-workflows.md). The [Critical Domain Invariants](../docs/verification/invariants.md) catalogue is especially relevant to tenant isolation, final authorization, path confinement, upload lifecycle, mutation boundaries, and audit guarantees; use the [Formal Methods policy](../docs/verification/formal-methods.md) for modeling and assurance boundaries. Do not duplicate those policies here.

- Classify by the highest credible risk (R0–R3) and record its minimum cumulative Gauntlet level (L1–L4) in the PR.
- Link affected Capability Ledger claims and invariant IDs where applicable; the ledger remains authoritative for claim status, runnable validations, and execution cadence.
- Apply the specialist review triggers above, especially final authorization, tenant isolation, path/symlink/TOCTOU safety, upload quarantine and promotion, worker replay/idempotency, storage durability, audit integrity, and resource exhaustion.
- Verify prohibited behavior as well as happy paths. Select negative, concurrency, replay, failure-injection, contract, and performance checks according to the changed boundary and risk.
- Record exact commands/workflows and observed results. Explicitly identify checks not run, blocked, failed, or not applicable; do not infer execution from a ledger command or CI configuration.
- Use the repository PR template for findings, dispositions, revalidation, role overlap, and human acceptance. Do not duplicate the canonical policies here.

For material or security-sensitive changes, use distinct implementation, adversarial-review, and verification passes where practical. Disclose overlap and unavailable independent human review; AI/model diversity does not establish independent human approval.

## PR/Commit Expectations (for `file-engine` changes)

When touching `file-engine`:

1. Keep change scope narrow and explain architectural impact.
2. Include commands run and outcomes in PR verification section.
3. Call out whether the change is:
   - baseline implementation,
   - hardening/refactor,
   - target-state preparation.
4. If docs are affected, update them in the same PR.

## Known Pitfalls to Avoid

- Editing only one proto mirror file.
- Updating docs without runnable verification.
- Introducing stale compose/setup commands that do not match current paths.
- Marking aspirational controls as implemented without tests.

## Quick Command Reference

From repository root:

```bash
cmp file-engine/api/proto/fileengine.proto file-engine/proto/fileengine.proto
cd file-engine && go test ./internal/config ./internal/logger ./internal/app/tasks -v
cd file-engine && go test ./tests/integration -run TestAsyncCreateFolderFlow -v
./file-engine/scripts/dev.sh
```
