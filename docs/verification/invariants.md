# Critical Domain Invariants

[//]: # (owner: Security Architecture)
[//]: # (review_cadence: Per release)
[//]: # (last_reviewed: 2026-12-11)

This document defines system-level guarantees across the Laravel control plane, Go File Engine API and worker, queues, scanners, and storage adapters. These are normative domain specifications, not claims that every guarantee is already implemented, tested, or formally proved.

The [Threat Model](../threat-model.md) remains authoritative for assets, threats, and trust boundaries. The [Capability Ledger](../capability-ledger.md) remains authoritative for implementation maturity and runnable validation. This document owns stable invariant definitions and their initial claim mappings; it is not another capability or findings registry.

## Specification conventions

- **MUST** describes a required system property; **MUST NOT** describes a prohibited outcome.
- A **protected operation** reads, discloses, creates, changes, moves, deletes, restores, publishes tenant-owned data, or changes security policy.
- A **trusted principal** is established by the configured authentication mechanism and represented in server-controlled request context. Client-supplied actor, role, or tenant fields are not trusted identity.
- A **resolved tenant** is selected and validated by the File Engine against server-owned membership or service-authorization data.
- A **canonical target** is the normalized logical resource identifier plus the backend-specific object or filesystem identity used for the actual operation.
- The **published namespace** is where ordinary authorized users can discover or retrieve an object. Staging and quarantine are not published.
- A **material operation** is a security-relevant read/disclosure, mutation, upload lifecycle transition, authorization denial, or administrative policy change that the system is required to audit.
- All supported storage adapters are in scope. An adapter may use different mechanisms, but it MUST preserve the observable property or explicitly declare that it cannot satisfy the contract.

## Invariant catalogue

| ID | Guarantee | Related Capability Ledger claims |
| :-- | :-- | :-- |
| **INV-TENANT** | Trusted tenant resolution and isolation | CL-012, CL-042, CL-046, CL-055, CL-064, CL-066–CL-068, CL-088, CL-089, CL-090 |
| **INV-AUTHZ** | Final authorization before protected effects | CL-012, CL-014, CL-015, CL-033, CL-046, CL-055, CL-067, CL-088, CL-089, CL-090 |
| **INV-PATH** | Storage-root and tenant-namespace confinement | CL-012, CL-015, CL-025, CL-037, CL-045, CL-059, CL-063 |
| **INV-LIFECYCLE** | Scan-gated upload publication | CL-025, CL-033, CL-040, CL-043, CL-047, CL-055, CL-068, CL-079, CL-080 |
| **INV-MUTATION** | Exclusive mutation boundary and truthful commit visibility | CL-025, CL-037, CL-045, CL-055, CL-066–CL-068 |
| **INV-AUDIT** | Attributable, durable, append-only audit evidence | CL-022, CL-032, CL-035, CL-046, CL-056, CL-064, CL-066–CL-068 |

Mappings are intentionally many-to-many. They identify claims that contribute evidence; they do not mean every mapped claim proves the whole invariant. Update mappings when claim scope or architecture changes.

## INV-TENANT — Trusted tenant resolution and isolation

**Normative guarantee**

For every accepted protected operation, the File Engine MUST resolve the effective tenant from trusted server-side identity and membership/authorization data. The operation's canonical target MUST belong to that resolved tenant's namespace. A client-controlled tenant identifier, path prefix, token field, forwarded header, or task payload MUST NOT independently grant or expand tenant scope.

**Required conditions**

1. The principal is authenticated and represented in server-controlled request context.
2. Tenant selection is validated against server-owned membership or service-authorization data.
3. The resolved tenant is bound to the operation and any asynchronous task derived from it.
4. The target namespace is derived from, or checked against, that resolved tenant; string-prefix coincidence alone is not proof of isolation.
5. Missing, ambiguous, invalid, or unavailable tenant-resolution data results in denial, not fallback to a default or caller-selected tenant.

**Prohibited outcomes**

- A caller reads or mutates another tenant's data by changing a request field, path, token field, header, or task payload.
- A service or worker acts on an unvalidated tenant supplied by an upstream caller.
- An operation is accepted when the principal's tenant membership cannot be established.

**Abstract safety condition**

For every accepted protected operation, the resolved tenant is a server-validated member of the principal's authorized tenants, and the target is confined to that tenant's namespace.

**Assumptions and boundaries**

The identity provider and server-owned membership source are trusted inputs whose integrity and availability must be addressed operationally. The invariant does not prescribe whether membership is stored in a database or provided by a service. Service-to-service principals must be defined separately from end-user identity.

## INV-AUTHZ — Final authorization before protected effects

**Normative guarantee**

Every protected read or mutation MUST be authorized at the File Engine enforcement boundary for the same principal, resolved tenant, action, canonical target, and applicable policy context used by the operation. Authorization MUST precede disclosure or side effects. Missing, invalid, ambiguous, or unavailable authorization context MUST deny the operation.

**Required conditions**

1. Authentication and tenant resolution satisfy INV-TENANT.
2. The decision evaluates applicable RBAC, path ACL, inheritance, and governance policy for the requested action and canonical target.
3. Deny-by-default applies when no valid allow decision exists.
4. The decision is bound to the operation identity and target; authorization for one tenant, action, or path cannot be reused for another.
5. Asynchronous work preserves an integrity-protected binding between the authorized operation and the task executed by the worker. The worker rejects altered, incomplete, or mismatched task context before a protected side effect.

**Prohibited outcomes**

- Laravel validation is treated as a substitute for File Engine enforcement.
- A worker executes a task whose actor, tenant, action, or target differs from the authorized operation.
- An authorization error, missing policy, or dependency failure is interpreted as allow.
- A check for one path or action is reused to authorize a different path or action.

**Abstract safety condition**

If a protected result is disclosed or a protected side effect occurs, there must be a valid allow decision bound to the same principal, tenant, action, target, and policy context.

**Open policy decision**

The architecture must specify the authorization consistency point for queued work: either policy is re-evaluated at execution, or an enqueue-time decision is carried in an integrity-protected, bounded authorization context with explicit expiry and revocation semantics. This choice must be documented before a formal model depends on stale-policy behavior. A queue message is not trustworthy merely because it originated inside the network.

## INV-PATH — Storage-root and tenant-namespace confinement

**Normative guarantee**

Every storage operation MUST act only on the canonical resource inside the configured storage root and resolved tenant namespace. Validation of a lexical path string alone is insufficient. Resolution and use MUST prevent traversal, symlink escape, and time-of-check/time-of-use substitution from redirecting an operation outside the authorized namespace.

**Required conditions**

1. Paths are normalized according to one documented canonicalization policy before authorization and execution.
2. The exact canonical target authorized is the target used by the storage operation; later re-resolution must not silently change its identity.
3. For local filesystems, symlinks, parent-directory replacement, mount behavior, and concurrent path changes are included in the confinement analysis.
4. For object stores, tenant key namespaces are paired with backend identity and access-policy restrictions. An object-key prefix by itself is not an authorization boundary.
5. The storage adapter exposes enough semantics to enforce and test the confinement contract.

**Prohibited outcomes**

- Traversal, alternate separators, encoding differences, symlinks, or races cause access outside the configured root or tenant namespace.
- Authorization is performed on one normalized path while the adapter operates on a different resolved object.
- An adapter silently provides weaker tenant isolation than the domain contract requires.

**Abstract safety condition**

For every storage effect, the resolved resource is within both the configured root and the resolved tenant namespace under the identity and resolution semantics of the selected adapter.

**Assumptions and boundaries**

The configured root, mount topology, storage credentials, and adapter implementation are trusted configuration inputs but must be constrained and monitored. Filesystem and object-store confinement are not interchangeable; each adapter needs its own conformance argument. This invariant does not claim that all object stores provide atomic rename or filesystem-style symlink semantics.

## INV-LIFECYCLE — Scan-gated upload publication

**Normative guarantee**

An uploaded object MUST NOT become visible in the published namespace unless the complete content has passed the required scanning and policy checks. A clean verdict MUST be trustworthy and bound to the exact immutable content version that is promoted. Malicious, failed, unavailable, unknown, stale, or mismatched verdicts MUST NOT be interpreted as clean.

**Required conditions**

1. Upload bytes remain in a non-published staging or quarantine location until promotion is authorized.
2. Completion and integrity checks establish the exact content version eligible for scanning.
3. The scanner verdict is authenticated or otherwise protected against substitution and bound to that content identity, such as an immutable version or digest.
4. The applicable scan policy is satisfied; a clean result for different content or an obsolete policy is insufficient.
5. Content cannot change between successful scanning and publication. If immutability cannot be guaranteed, content is revalidated before publication.
6. Scanner timeout, crash, malformed response, unavailable service, or indeterminate verdict leaves the object unpublished in a recoverable quarantine or failed state.
7. Promotion publishes only the verified content. Retries and duplicate completion requests cannot bypass the gate.
8. Every quarantine restoration requires a fresh explicit clean scan before publication, including when the legacy reprocess flag is false or omitted. Operator approval does not replace the scan.
9. Deployment configuration MUST default to mandatory scanning and reject attempts to disable the gate. A simulated scanner MUST NOT be available outside explicitly selected dev/test profiles.

**Prohibited outcomes**

- An unknown or failed scanner result becomes clean.
- Bytes are replaced after scanning but before promotion without a new verdict.
- An incomplete upload or untrusted scan response is published.
- A retry, replay, or alternate API path skips quarantine or scanning.

**Abstract safety condition**

For every object visible in the published namespace, a successful policy-compliant scan verdict exists for the exact content identity and policy version of that object, and that identity has not changed between verdict and publication.

**Assumptions and open decisions**

The scanner identity, verdict authenticity, content-identity mechanism, supported scan policy, and behavior for policy changes must be explicit. State names may vary by implementation; the safety condition does not depend on a particular enum. A quarantine state is not proof that scanning has occurred.

## INV-MUTATION — Exclusive mutation boundary and truthful commit visibility

**Normative guarantee**

All persistent filesystem/object mutations for this platform MUST be executed by the Go File Engine data plane through approved storage adapters. Laravel may authorize, validate business intent, orchestrate, and report status, but MUST NOT directly mutate managed storage. A protected mutation MUST NOT be reported as successful or become visible in its final namespace until the adapter has completed the required commit semantics.

**Required conditions**

1. Mutation authority is confined to the File Engine execution path and its least-privilege storage identity.
2. Every mutation is authorized under INV-TENANT and INV-AUTHZ and confined under INV-PATH.
3. For staged writes and upload promotion, incomplete content is not exposed in the final namespace.
4. For operations whose backend cannot provide a single atomic primitive, such as cross-device moves or object-store copy/delete, the adapter defines observable intermediate states, recovery behavior, and truthful task outcomes.
5. Retries, duplicate task delivery, and worker restarts do not turn a partially completed operation into false success or an unauthorized repeated effect.
6. Task status and client responses distinguish committed success, terminal failure, and indeterminate/reconciliation-required outcomes.

**Prohibited outcomes**

- Laravel, a client, or an unrelated worker bypasses the File Engine mutation boundary.
- A partial object is reported as committed or exposed as a completed final object.
- A task is marked successful before its required storage effect is committed.
- A non-atomic backend operation is described as atomic without evidence of equivalent observable semantics.

**Abstract safety condition**

Every managed storage mutation is attributable to an authorized File Engine execution, and a reported success implies that the operation's documented commit condition is satisfied. Where an adapter cannot provide atomicity, externally observable state and recovery status remain consistent with its declared contract.

**Assumptions and boundaries**

This invariant does not assert that every backend supports atomic rename, transactions, or rollback. Atomicity is defined per operation and adapter by observable publication and recovery semantics. The storage adapter contract and task state model must make these differences explicit.

## INV-AUDIT — Attributable, durable, append-only audit evidence

**Normative guarantee**

Every material operation MUST produce durable audit evidence identifying the authenticated actor or service, resolved tenant, action, target/resource reference, correlation or operation identifier, decision or outcome, and event time. Audit history used as evidence MUST be protected against silent alteration or deletion by the ordinary application identity.

**Required conditions**

1. Actor and tenant attribution come from trusted execution context, not unvalidated request fields.
2. The event distinguishes authorization denial, accepted execution, success, failure, and indeterminate outcome where applicable.
3. The event is correlated across request, task, worker, and storage operation where those stages exist.
4. A successful material operation is not acknowledged as complete until its primary audit record is durably persisted, or an equivalent durable outbox guarantees delivery.
5. The application runtime identity cannot update or delete protected audit history. Administrative or infrastructure-level tampering remains a separate threat addressed by the Threat Model and deployment controls.
6. External sink delivery failures are observable and recoverable; they do not silently erase primary evidence or falsely imply successful external delivery.

**Prohibited outcomes**

- A material operation has no attributable audit record.
- A successful operation is acknowledged while its only audit evidence remains volatile or has been silently dropped.
- The ordinary application identity can rewrite or delete protected audit history.
- A sink delivery failure is represented as successful delivery.

**Abstract safety condition**

For every completed material operation, a durable audit event exists bound to its actor, tenant, action, resource, correlation identifier, and outcome; the ordinary application identity cannot rewrite or delete that event.

**Assumptions and open decisions**

The durability boundary, outbox/transaction strategy, retention, clock source, and privileged-administrator threat model must be defined by the selected deployment. If policy permits fail-open behavior when audit persistence is unavailable, that exception must be explicit, risk-approved, and reflected in relevant capability claims; it is not the default specified here.

## Cross-invariant obligations

The guarantees compose; none substitutes for another.

- INV-TENANT establishes whose tenant scope applies; INV-AUTHZ decides whether that principal may perform the requested action.
- INV-PATH binds the authorization decision to the actual storage resource.
- INV-LIFECYCLE constrains when uploaded bytes may enter the published namespace.
- INV-MUTATION constrains who may change managed storage and when a mutation may be reported as committed.
- INV-AUDIT records the attributable decision and outcome across those transitions.

A single operation may be subject to all six invariants. A test or claim mapped to one invariant does not automatically establish the others.

## Specification maturity

These invariants are specified in reviewable natural language and abstract safety conditions. The bounded upload scan-gate abstraction of INV-LIFECYCLE, with INV-MUTATION as a related boundary, has been model-checked in TLA+/TLC; see [conformance and limitations](upload-scan-gate-conformance.md). No complete invariant set has been encoded in Lean, proved against the implementation, or comprehensively mapped to implementation code. Existing Capability Ledger statuses and test results remain unchanged. No implementation or proof status may be inferred from this document.

The open policy decisions above must be resolved before a formal model depends on them. Changes to an invariant's meaning require review of affected claim mappings, Threat Model assumptions, architecture decisions, and implementation-conformance evidence.
