# Verification Strategy

[//]: # (owner: Engineering Governance)
[//]: # (review_cadence: Per release)
[//]: # (last_reviewed: 2026-12-17)

This directory defines how changes are verified before their claims are promoted or maintained. It is a policy and traceability layer over the repository's existing tests, CI workflows, threat model, architecture decisions, and Capability Ledger. It does not introduce a new implementation-status ledger.

## Documents

- [The Gauntlet](gauntlet.md) — cumulative verification levels, evidence expectations, and promotion discipline.
- [Risk Profiles](risk-profiles.md) — how to classify a change and select the minimum verification depth.
- [Risk-Driven Verification Planning](risk-driven-planning.md) — deterministic change-to-invariant mapping, conservative fallback, planner output, and report-only rollout.
- [Risk-to-Evidence Observation](risk-to-evidence.md) — Stage 7B effective-risk resolution, scoped PR assurance record and report-only completeness pilot.
- [Evidence Operations](evidence-operations.md) — ownership, execution cadence, failure interpretation, rerun policy, timeouts, and evidence retention.
- [Behavioral Acceptance Pilot](behavioral-acceptance.md) — existing test inventory, upload-lifecycle and caller-bound cross-tenant folder acceptance slices, scenario traceability, and BDD tooling decision.
- [Critical Domain Invariants](invariants.md) — normative definitions, safety conditions, assumptions, and initial claim mappings.
- [Formal Methods](formal-methods.md) — modeling workflow, assurance boundaries, implementation conformance, and future tool policy.
- [Upload Scan-Gate Model Conformance](upload-scan-gate-conformance.md) — Stage 6E TLA+/TLC pilot reconciled in Stage 7A.4, assumptions, negative controls, reachability witnesses, and Go/PHP evidence mapping.
- [Legacy Formal Invariants entry point](formal-invariants.md) — compatibility link to the two canonical documents.
- [Adversarial Review](adversarial-review.md) — review principles, specialist triggers, findings, reviewer independence, and revalidation.
- [Multi-Agent Verification Workflows](agent-workflows.md) — role separation, handoffs, model diversity, disagreement handling, and human acceptance.

## Sources of truth

- [Capability Ledger](../capability-ledger.md) remains the single source of truth for capability claims, runnable validations, execution cadence, and claim-to-evidence traceability.
- [Threat Model](../threat-model.md) remains authoritative for threats, trust boundaries, assets, and threat/control analysis.
- [ADRs](../adr/) record accepted or proposed architectural decisions.
- The Gauntlet and risk profiles define verification policy; they do not assert that a test, control, or formal proof already exists.
- Adversarial review defines how reviewers challenge changes and report findings; it does not establish that a capability is implemented or validated.

## Core rules

1. Classify the change by its highest credible risk, not by the size of its diff or the author's estimate of effort.
2. Apply verification levels cumulatively: higher levels retain the lower-level checks.
3. Evidence must identify what was run, against which change, and what result was observed. A command listed in the Capability Ledger is not proof that it ran for a particular PR.
4. A claim is not promoted because documentation or a model exists. The implementation and its observable behavior must be verified.
5. Use formal methods selectively for small, critical invariants. The invariant catalogue defines domain guarantees; the formal-methods policy defines modeling and assurance. A model or proof is not evidence that Go/PHP code conforms without separate implementation-level evidence.
6. Review depth follows the highest applicable risk profile. AI-assisted review is supplementary and does not substitute for independent human review.

<!--
## Scope of this baseline

Stage 4 establishes reviewable specifications only. Existing tests, scripts, CI jobs, and formal-methods tooling remain unchanged. No Lean implementation, mandatory proof gate, coverage threshold, mutation-testing threshold, or repository-wide risk score is introduced.

-->
