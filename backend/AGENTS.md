# AGENTS.md

Scope: `backend/` (Laravel control-plane scaffold)

## Instruction precedence and source of truth

- The repository-root `AGENTS.md` applies to all backend work.
- This nearest scoped guide (`backend/AGENTS.md`) adds backend-specific rules and takes precedence only when a backend-specific instruction conflicts with a general instruction in the root guide.
- The Capability Ledger (`docs/capability-ledger.md`) is authoritative for implementation status and claim validations; it is not an instruction-precedence document.
- `docs/setup.md` is authoritative for supported local setup commands.
- `README.md` and `docs/governance.md` provide project context; they do not override the root or scoped agent instructions.

Do not interpret this ordering as allowing backend-specific guidance to weaken repository-wide security or architectural invariants.

## Backend reality check (important)

- `backend/` has a baseline-validated VS-001 control-plane slice, but is not a feature-complete control plane yet.
- Do **not** present backend endpoints as production-ready unless validated by runnable checks.
- Keep claims aligned with the ledger (`CL-008`, `CL-018`, `CL-020`, and `CL-031` define the backend baseline contract).

## Change expectations for backend edits

- Follow Laravel/PHP conventions and PSR-4 compatibility.
- Prefer small, explicit changes over broad scaffold rewrites.
- Preserve clear separation of concerns:
  - Controllers: request/response orchestration
  - Services: integration/business logic
  - Routes/config: minimal, declarative wiring
- Avoid introducing target-state claims in code comments, docs, or PR text without validation evidence.

### Adversarial Review Focus

When reviewing backend changes, prioritize:

#### Authorization and identity

- Authentication and authorization enforcement.
- Tenant isolation and ownership validation.
- Prevention of client-controlled privilege escalation.
- Consistency between backend identity and File Engine identity.

#### **API boundaries**
- Request validation and Form Request usage.
- Incorrect HTTP status codes and error responses.
- API contract compatibility.
- Safe propagation of correlation and tracing headers.

#### **Control-plane orchestration**

- Correct task creation and status tracking.
- Failure handling when the File Engine is unavailable.
- Retry behavior and duplicate requests.
- Timeout handling and partial failures.

#### **Database integrity**

- Transaction boundaries.
- Migration reversibility.
- Referential integrity.
- Concurrent updates and inconsistent task states.

#### **Security and observability**

- Sensitive information exposure.
- Secret and token leakage.
- Auditability of privileged operations.
- Actionable error logging without sensitive payloads.

Do not introduce backend filesystem mutations.
All filesystem execution remains the responsibility of the File Engine.

## Validation baseline for backend changes

Run from repository root unless noted:

- `cd backend && composer validate --strict`
- `cd backend && php -l app/Http/Controllers/FolderController.php && php -l app/Http/Controllers/TaskController.php && php -l app/Services/FileEngineService.php`
- `cd backend && ./scripts/smoke.sh`
- `docker compose build --pull && docker compose up -d && ./scripts/wait-for-http.sh http://localhost:8080/healthz 120 && ./scripts/wait-for-http.sh http://localhost:8081/healthz 120 && ./scripts/e2e/vs001_create_folder.sh && docker compose down -v`

If you add executable backend behavior, also add/update focused tests and include exact commands used to validate.

## Verification workflow

For backend changes, start at the [Verification Strategy](../docs/verification/README.md). Apply its [risk profiles](../docs/verification/risk-profiles.md), [Gauntlet](../docs/verification/gauntlet.md), [adversarial-review policy](../docs/verification/adversarial-review.md), and [multi-agent workflow](../docs/verification/agent-workflows.md). Consult [Critical Domain Invariants](../docs/verification/invariants.md) and the [Formal Methods policy](../docs/verification/formal-methods.md) when a change affects a stated guarantee or its verification. Do not duplicate those policies here.

- Classify the whole change by its highest credible risk (R0–R3) and record the corresponding minimum Gauntlet level (L1–L4) in the PR.
- Link affected Capability Ledger claims and invariant IDs where applicable; the ledger remains authoritative for claim status and runnable validation.
- Prioritize backend-specific risks already listed above: identity/authorization propagation, tenant ownership, API contract/error semantics, orchestration retries/timeouts, database transactions, and sensitive data exposure.
- Record exact checks and observed results. Mark checks not run, blocked, failed, or not applicable explicitly; do not infer success from a command's presence in the ledger.
- Use the repository PR template for review findings, dispositions, role overlap, verification, and human acceptance. Do not duplicate the canonical policies here.

For material backend changes, separate implementation, adversarial review, and verification passes where practical. Disclose role overlap and unavailable independent human review; AI/model diversity is not independent human approval.

## Documentation hygiene

When backend behavior or boundaries change, update the minimum necessary docs so they stay consistent:

- `README.md` (only if user-visible architecture/status language changes)
- `docs/capability-ledger.md` (when a backend claim or validation command changes)

Prefer linking to canonical docs rather than duplicating instructions.
