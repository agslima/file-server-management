Summary

<!-- Explain what changed and why. Keep this focused on observable behavior. -->Change classification

- [ ] Bug fix
- [ ] Feature
- [ ] Refactoring
- [ ] Security hardening
- [ ] Infrastructure / CI/CD
- [ ] Documentation
- [ ] Tests

Affected components:

- [ ] Backend (PHP / Laravel)
- [ ] File Engine (Go)
- [ ] API / Protobuf / gRPC
- [ ] Database / migrations
- [ ] Storage / filesystem
- [ ] Workers / queues
- [ ] Docker / infrastructure
- [ ] CI/CD / supply chain
- [ ] Documentation

Risk assessment

Select the highest applicable risk profile and its minimum cumulative Gauntlet level. Use the canonical [Risk Profiles](docs/verification/risk-profiles.md) and [Gauntlet](docs/verification/gauntlet.md); do not average risks or downgrade a change because most files are low-risk.

Risk profile:

- [ ] R0 — Routine (minimum L1): no material behavior, privilege, data-integrity, or operational effect.
- [ ] R1 — Bounded (minimum L2): limited local behavior/contract change without new trust-boundary or privilege implications.
- [ ] R2 — High (minimum L3): authn/authz, tenant-scoped data, uploads, storage, async execution, auditability, secrets, supply chain, deployment, or recovery.
- [ ] R3 — Critical (minimum L4): possible tenant-boundary crossing, final-authorization bypass, storage-root escape, unscanned promotion, protected-data corruption/deletion, material audit falsification, or critical-invariant change.

Minimum Gauntlet level (cumulative):

- [ ] L1 — Fast feedback
- [ ] L2 — Behavioral acceptance
- [ ] L3 — Adversarial assurance
- [ ] L4 — High assurance / formal reasoning

Risk rationale:

<!-- Explain the potential impact and affected trust boundaries. -->

Risk-driven planner output (advisory only):

- Planner artifact / Actions run:
- [ ] Reviewed the generated path-to-invariant recommendations.
- [ ] Confirmed or corrected the affected invariant IDs based on semantic code review.
- [ ] Reviewed any unmapped-path R3/L4 fallback and its candidate invariant domains.

<!-- The planner is report-only. Its output does not replace the author's risk rationale or human review. -->

Stage 7B assurance record (report-only observation): copy the single `fsm-assurance` JSON block from [Risk-to-Evidence Observation](docs/verification/risk-to-evidence.md), fill the current full base/head SHAs, reviewed risk and triage. For effective R3/L4 include all six evidence dispositions, bounded argument, assumptions, limitations and review disclosure. Effective risk is max(planner, reviewed); no lower reviewed rating waives the floor. Machine completeness is not approval. Do not claim unexecuted checks passed.

Capability Ledger

Related claims:

<!-- Example: CL-002, CL-018, CL-020 -->

Related invariants:

<!-- Example: INV-TENANT, INV-AUTHZ, INV-PATH; identify only guarantees materially affected. -->

Ledger impact:

- [ ] No capability claim affected.
- [ ] Existing capability improved or modified.
- [ ] New capability implemented.
- [ ] Target-state capability partially implemented.
- [ ] Existing claim needs correction or clarification.

Evidence and validation:

<!-- Reference the exact ledger entry, validation command, test, or evidence. -->Automated validation

Confirm the applicable CI checks have passed.

- [ ] Build / compilation
- [ ] Unit tests
- [ ] Integration tests
- [ ] Lint / formatting
- [ ] Static analysis
- [ ] Security / dependency scanning
- [ ] Container / infrastructure validation
- [ ] Generated artifact consistency

CI run / evidence:

<!-- Link the GitHub Actions run or identify the relevant checks. -->Locally executed commands:

# List relevant commands and their results.

Not applicable / not executed:

<!-- Explain why an expected check was not applicable or could not be executed. -->Adversarial review

Review the final diff after implementation and automated validation. Scale the depth of review to the risk level. Follow [Adversarial Review](docs/verification/adversarial-review.md) and [Multi-Agent Verification Workflows](docs/verification/agent-workflows.md); these documents define the canonical method and role handoffs.

Core review

- [ ] Correctness: Does the change behave as intended? Are edge cases, failure paths, and concurrency considered?
- [ ] Security: Does it preserve authentication, authorization, tenant isolation, and trust boundaries?
- [ ] Testing: Do tests cover expected behavior, negative cases, and relevant failure scenarios?
- [ ] Maintainability: Are responsibilities, interfaces, error handling, and abstractions appropriate?
- [ ] Contracts and documentation: Are API contracts, configuration, generated artifacts, and relevant documentation consistent?

Conditional specialist review

Check the applicable areas:

- [ ] Filesystem / storage: Path traversal, symlink attacks, TOCTOU, permissions, namespace escape, and tenant isolation.
- [ ] Authentication / authorization: Privilege escalation, identity normalization, ownership checks, and authorization across asynchronous boundaries.
- [ ] Upload lifecycle: Quarantine bypass, scan enforcement, invalid state transitions, duplicate completion, replay, partial uploads, and staged-file promotion.
- [ ] Workers / queues: Idempotency, duplicate execution, retries, recovery, concurrency, task-state consistency, and auditability.
- [ ] API / contracts: Protobuf compatibility, generated artifacts, gRPC/HTTP gateway behavior, Laravel-Go integration, and error semantics.
- [ ] Database / integrity: Transaction boundaries, migration reversibility, referential integrity, and concurrent updates.
- [ ] Performance / resource usage: Streaming behavior, memory consumption, unbounded concurrency, queue latency, and database/storage bottlenecks.
- [ ] Infrastructure / supply chain: Container privileges, exposed services, secrets, dependency integrity, and CI workflow permissions.
- [ ] Observability: Sensitive data exposure, useful correlation fields, and actionable error reporting.

Review findings

- [ ] No actionable findings remain.
- [ ] Findings were fixed and relevant validation was rerun.
- [ ] Deferred or disputed findings are documented below.

| Severity | Confidence | Finding / evidence | Disposition / rationale |
|---|---|---|---|
| Critical | Confirmed / Probable / Speculative | | Fixed / Deferred / Rejected |
| High | Confirmed / Probable / Speculative | | Fixed / Deferred / Rejected |
| Medium | Confirmed / Probable / Speculative | | Fixed / Deferred / Rejected |
| Low | Confirmed / Probable / Speculative | | Fixed / Deferred / Rejected |

Review roles and handoff:

- Implementer / role:
- Adversarial reviewer / role:
- Verification reviewer / role:
- Documentation / traceability steward (if applicable):
- Role overlap (identify who performed multiple roles):
- Independent qualified human review: available / unavailable / not applicable
- AI model/session diversity used (if applicable; not independent human approval):

Review method:

- [ ] Independent human reviewer
- [ ] AI-assisted adversarial pass
- [ ] Adversarial self-review
- [ ] Lightweight R0 review

Review limitations:

<!-- Identify missing independent review, unavailable tooling, or unverified assumptions. -->Post-review verification

For each material check, record its actual status as passed, failed, not run, blocked, or not applicable, plus a command/workflow name and evidence pointer.

- [ ] Relevant build, tests, lint, and static analysis were rerun after fixes.
- [ ] Relevant Capability Ledger validation commands were rerun.
- [ ] Cross-component integration tests were rerun when applicable.
- [ ] Performance validation was performed when the change could materially affect performance.
- [ ] No unintended generated artifacts or unrelated changes remain.

Documentation and operational impact

- [ ] [`docs/capability-ledger.md`](docs/capability-ledger.md) updated when implementation status or evidence changed.
- [ ] [`docs/setup.md`](docs/setup.md) updated when setup or local development procedures changed.
- [ ] Relevant API, architecture, security, or operational documentation updated.
- [ ] No documentation changes required.

Human acceptance

- Residual risks accepted or deferred:
- Maintainer decision and rationale:

Final checklist

- [ ] The diff contains only intended changes.
- [ ] No secrets, credentials, tokens, or sensitive data are included.
- [ ] No unsupported production-readiness or capability claims were introduced.
- [ ] Known limitations and follow-up work are documented.
- [ ] The change complies with the repository root and scoped "AGENTS.md" instructions.

Additional notes

<!-- Include rollout considerations, compatibility notes, known risks, or follow-up work. -->
