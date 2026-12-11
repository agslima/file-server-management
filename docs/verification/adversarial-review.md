# Adversarial Review & Change Verification

[//]: # (owner: Engineering Governance)
[//]: # (review_cadence: Per release)
[//]: # (last_reviewed: 2026-12-11)

This document defines the repository-wide methodology for adversarial review. It complements, but does not replace, the [Gauntlet](gauntlet.md), [Risk Profiles](risk-profiles.md), [Critical Domain Invariants](invariants.md) and [Formal Methods](formal-methods.md), [Capability Ledger](../capability-ledger.md), and [Threat Model](../threat-model.md).

The objective is to find defects that ordinary implementation and happy-path validation may miss: security vulnerabilities, invalid assumptions, missing failure-path coverage, architectural violations, and regressions. Review changes as if they may be merged unless explicitly identified as exploratory.

## 1. Operating principles

1. **Challenge assumptions.** Treat design assumptions, authorization decisions, trust relationships, and failure handling as hypotheses to test, not facts to accept.
2. **Search for prohibited outcomes.** Ask how the change could permit unauthorized access, cross-tenant effects, unsafe mutation, data loss, evidence tampering, or denial of service.
3. **Inspect enforcement boundaries.** Verify controls at the boundary where an operation is actually executed. Do not assume an upstream check alone protects a downstream worker or storage operation.
4. **Separate discovery from confirmation.** A reviewer proposes findings; the implementation, reproducible evidence, and relevant tests determine whether they are valid.
5. **Make findings actionable.** A finding identifies the affected behavior or location, preconditions, impact, and evidence or reproduction path.
6. **Disclose review limitations.** State what was not inspected, which checks were unavailable, and whether review was independent.

Review depth must follow the highest credible [risk profile](risk-profiles.md), not diff size or implementation effort. The [Gauntlet](gauntlet.md) defines cumulative verification expectations.

## 2. Review timing and scope

For implementation changes, perform the final adversarial review after implementation is complete and relevant build, tests, lint, and static-analysis checks have been executed. This avoids reviewing transient intermediate states. Earlier targeted reviews are appropriate for design decisions or especially sensitive changes, but they do not replace the final review.

A review should cover, as applicable:

- **Correctness:** logic errors, invalid assumptions, edge cases, state transitions, races, idempotency, and unintended behavior.
- **Security:** authentication, authorization, tenant isolation, input validation, secrets, unsafe data handling, and weakened controls.
- **Testing:** missing positive, negative, boundary, failure-recovery, concurrency, replay, and compatibility cases.
- **Architecture and maintainability:** ownership boundaries, coupling, unnecessary complexity, duplicated logic, and repository conventions.
- **Contracts and documentation:** API/schema compatibility, operational procedures, ADRs, threat analysis, and Capability Ledger claims affected by the change.

A documentation-only or test-only change receives a proportionate review. Do not skip review merely because a diff is small if it changes a security policy, a promoted capability claim, or an operational procedure. A human may explicitly waive a review; record the waiver and its rationale in the handoff.

## 3. Specialist review triggers

Add focused specialist review when the changed behavior warrants it. These are review dimensions, not a requirement to create separate agents or reports for every change.

### Security review

Required for changes involving:

- Authentication, authorization, RBAC/ACL, tenant resolution, or tenant isolation.
- Filesystem operations, path normalization, symlink handling, or storage-root confinement.
- Upload lifecycle, quarantine, malware scanning, verdict handling, and promotion.
- Storage adapters, access policies, service identity, secrets, or sensitive-data handling.

### Security-hardening review

For filesystem syscalls, path resolution, permissions, symlinks, or storage isolation, examine safer APIs, restrictive flags, atomic operations, race windows, and least-privilege enforcement.

### Performance and resilience review

For upload/download streaming, filesystem traversal, metadata operations, storage adapters, database-intensive paths, Redis queues, worker concurrency, retries, and high-throughput paths, examine resource bounds, backpressure, timeouts, cancellation, contention, and regression risk.

### API and contract review

For protobuf definitions, generated artifacts, gRPC/HTTP gateway behavior, Laravel-to-Go communication, and request/response changes, examine compatibility, validation consistency, error semantics, and versioning.

### Infrastructure and supply-chain review

For Dockerfiles, container permissions, network exposure, GitHub Actions, dependencies, CI/CD, image provenance, vulnerability scanning, and deployment configuration, examine privilege, provenance, secret exposure, and trust boundaries.

## 4. Adversarial techniques

Select techniques based on the affected behavior and available evidence. This is a review guide, not a mandate to introduce every tool or technique.

- **Static inspection:** trace callers and data flow; inspect authorization checks, validation, error paths, configuration, dependency use, and security-sensitive APIs. Use existing linters and static analyzers where available.
- **Behavioral testing:** exercise denied operations, malformed and boundary inputs, invalid state transitions, retries, replay, partial failure, concurrency, and recovery.
- **Property and fuzz testing:** probe broad input spaces and invariants where existing harnesses make this practical.
- **Differential and contract testing:** compare behavior across service boundaries, implementations, versions, or documented contracts.
- **Failure injection:** examine dependency timeouts, unavailable scanners/storage/queues, interrupted writes, duplicate delivery, and cancellation.
- **Performance analysis:** inspect algorithmic complexity, resource limits, contention, and realistic load where the change affects critical paths.
- **Formal reasoning:** use invariant models or proofs only where selected by the formal-invariant strategy. A model or proof does not establish that production code conforms without separate implementation evidence.

Do not claim that a technique or tool was used unless it was actually executed and its result inspected.

## 5. FSM-specific adversarial focus

Use the existing [Threat Model](../threat-model.md) as the authoritative threat and trust-boundary analysis. This section highlights review questions; it is not a second threat model.

- **Identity, authorization, and tenant isolation:** Can a caller forge identity context, choose another tenant, bypass final authorization, exploit stale permissions, or confuse service identity with user identity?
- **Filesystem paths and mutation:** Can normalization, encoding, symlinks, mount behavior, TOCTOU, or concurrent operations escape the intended storage root or affect another tenant? Does mutation remain within the File Engine execution boundary?
- **Upload quarantine and scanning:** Can unknown, failed, stale, or mismatched scan results be treated as clean? Can content change between scanning and promotion? Are object identity and version/hash bound to the verdict?
- **Asynchronous execution:** Can duplicate, delayed, reordered, replayed, or tampered tasks violate idempotency or state transitions? Are retries bounded and safe after partial effects?
- **Supply chain and CI:** Can untrusted workflow input, compromised dependencies, excessive token permissions, mutable artifacts, or deployment credentials cross a trust boundary?
- **Auditability:** Can actor/tenant attribution be lost, or can material evidence be forged, suppressed, or rewritten?

For filesystem mutations, inspect the File Engine as the final execution boundary; do not assume the Laravel control plane alone enforces the invariant.

## 6. Reviewer independence and AI-assisted review

Prefer a reviewer who did not implement the change, especially for R2/R3 work. Where multiple qualified reviewers are available, assign focused objectives and give each reviewer the diff and relevant objective before supplying implementation rationale, unless context is necessary to avoid a misleading review.

Reviewers should not modify the implementer's working tree. If additional changes are needed to reproduce or investigate a finding, use an isolated worktree or separate branch where available.

AI agents may assist with adversarial discovery, specialist analysis, test design, and evidence review. Model rotation (for example, using a different model for review) can reduce shared blind spots, but **different AI models do not constitute independent human review**. AI output is not proof of correctness, security, or independence; findings must be checked against the actual code and evidence.

This repository may operate with a single human maintainer. When no independent qualified human reviewer is available:

- Do not fabricate independent review through multiple AI agents or accounts.
- Perform and label an explicit adversarial self-review.
- Record AI review separately from human review and identify its scope.
- Record that independent human review was unavailable.
- Retain human maintainer responsibility for acceptance and merge decisions.

Independent human review becomes applicable when another qualified contributor is available. Do not impose an approval workflow that cannot be satisfied by the current maintainer arrangement; any future enforcement must reflect actual reviewer availability and repository governance.

For low-risk changes, logical review roles may be combined when necessary. For high-risk changes, preserve separation between implementation, adversarial review, and verification as far as the available people and tools allow, and disclose any unavoidable overlap.

## 7. Findings: severity, confidence, and disposition

Keep three dimensions distinct.

### Severity

- **Critical:** exploitable security vulnerability, major authorization bypass, or serious data-integrity failure.
- **High:** significant correctness, security, or reliability defect.
- **Medium:** meaningful weakness, missing coverage, or maintainability concern.
- **Low:** minor improvement or non-blocking observation.

Severity describes potential impact, not certainty that the finding is real.

### Confidence

- **Confirmed:** reproduced or directly demonstrated by implementation evidence.
- **Probable:** supported by a credible code path or evidence, but not fully reproduced.
- **Speculative:** plausible concern that needs more evidence.

Confidence describes evidential strength, not impact. A speculative Critical-impact scenario must be investigated; it must not be presented as a confirmed vulnerability.

### Disposition

- **Accepted:** finding is valid and will be addressed.
- **Fixed:** remediation is implemented and revalidated.
- **Deferred:** accepted risk or remediation is postponed with an owner/rationale and, where appropriate, a follow-up issue.
- **Rejected:** evidence shows the finding is invalid, not applicable, or based on a mistaken assumption; record the reasoning.

For each actionable finding, record enough information to review it: severity, confidence, affected behavior/location, preconditions, impact, evidence or reproduction, related Capability Ledger claim(s) and invariant(s) where applicable, and disposition. Do not create a parallel findings ledger. Track ordinary findings in the PR discussion/review and link recurring architectural concerns to the relevant ADR, threat-model section, or Capability Ledger claim.

Validate findings against the actual implementation and intended scope. Fix confirmed defects or document justified deferrals. Do not silently dismiss material security or correctness concerns.

## 8. Remediation and revalidation

After addressing review findings:

- Re-run relevant build and test commands.
- Re-run applicable lint and static analysis.
- Re-run claim-specific Capability Ledger validations.
- Re-run integration or end-to-end tests when cross-component behavior is affected.
- Re-run benchmarks or performance checks when the change may materially affect performance.
- Verify that the remediation did not weaken another control or create a new failure mode.

A review finding being closed does not itself promote a capability claim. Claim status remains governed by the Capability Ledger and its required evidence. Do not report a change as fully validated if required checks were not executed or failed; identify unavailable or failed checks explicitly.

## 9. Review completion and handoff

Before reporting completion, summarize:

1. Review scope, risk profile, and review objectives.
2. Reviewers and logical responsibilities, including any overlap.
3. Findings identified, their severity/confidence, and remediation or disposition.
4. Checks and validation commands actually executed, with results.
5. Reviewers, techniques, or checks not used and why.
6. Remaining risks, assumptions, and unknowns.
7. Related Capability Ledger claims and invariant references, where applicable.

Stop additional review rounds when no new actionable findings emerge and remaining observations repeat previously evaluated concerns. The final report must distinguish verified behavior from assumptions and unverified capabilities.

## 10. Relationship to other repository policy

- [Risk Profiles](risk-profiles.md) determine the minimum review/verification depth.
- [The Gauntlet](gauntlet.md) defines cumulative verification levels and evidence expectations.
- [Critical Domain Invariants](invariants.md) defines normative domain guarantees; [Formal Methods](formal-methods.md) governs modeling, proof interpretation, and implementation-conformance arguments.
- The [Capability Ledger](../capability-ledger.md) remains the only source of truth for capability status and claim-to-evidence traceability.
- The [Threat Model](../threat-model.md) remains authoritative for threats, assets, trust boundaries, and threat/control analysis.
- Root and scoped `AGENTS.md` files provide agent operating instructions. They may specialize this methodology but must not weaken repository-wide security or architectural invariants.

This policy documents the review method. It does not add new CI jobs, mandatory tools, numeric quality thresholds, or independent-human-review gates in the absence of an available independent reviewer.
