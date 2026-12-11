# Verification Risk Profiles

[//]: # (owner: Security & Engineering Governance)
[//]: # (review_cadence: Per release)
[//]: # (last_reviewed: 2026-12-11)

Risk profiles determine the minimum Gauntlet depth for a change. Classify the change before implementation or during planning, then revisit the classification if its scope or affected trust boundary changes.

## Profiles

| Profile | Typical impact | Minimum Gauntlet depth |
| :-- | :-- | :-- |
| **R0 — Routine** | Documentation, formatting, isolated refactoring, or internal changes with no material behavior, privilege, data-integrity, or operational effect. | **L1** |
| **R1 — Bounded** | Local behavior or contract changes with limited blast radius, reversible effects, and no new trust-boundary or privilege implications. | **L2** |
| **R2 — High** | Changes affecting authentication/authorization, tenant-scoped data, uploads, storage adapters, async execution, auditability, secrets, dependency/supply-chain controls, deployment exposure, or operational recovery. | **L3** |
| **R3 — Critical** | Changes that can cross tenant boundaries, bypass final authorization, escape storage roots, promote unscanned content, corrupt/delete protected data, forge or suppress material audit evidence, or alter a critical security invariant. | **L4** |

The minimum level is cumulative: R2 requires L1–L3, and R3 requires L1–L4. For R3, L4 currently means an explicit invariant-focused assurance argument, adversarial evidence, assumptions/limitations, and implementation-conformance review. A theorem-prover proof is not a repository-wide prerequisite: formal-proof tooling and CI enforcement are deferred, and a formal model is introduced only when selected for a specific invariant.

## Classification rules

Use the highest applicable profile. Do not average risks or downgrade a change because most of its files are low-risk.

Consider:

- **Confidentiality:** could data become visible to another tenant or unauthorized principal?
- **Integrity:** could an unauthorized or partial mutation occur, or could a policy/audit record be altered?
- **Availability and recoverability:** could a failure cause broad outage, unrecoverable data loss, queue amplification, or unsafe recovery?
- **Privilege and trust boundaries:** does the change affect identity, authorization, tenant mapping, service trust, worker execution, or storage credentials?
- **Blast radius and reversibility:** how many tenants, objects, services, or environments could be affected, and can the effect be safely rolled back?
- **Adversarial exposure:** does untrusted input, external content, asynchronous replay, concurrency, or dependency compromise enter the path?

## Trigger rules

- Any change to tenant resolution/isolation, final authorization, path canonicalization/root confinement, or privileged filesystem mutation is at least R3.
- Any change to upload quarantine, malware verdict handling, scan-to-promote transitions, or storage commit semantics is at least R2; it is R3 if it can permit unscanned promotion, cross-tenant access, or unsafe overwrite.
- Any change to audit attribution, append-only enforcement, evidence integrity, or policy decision recording is at least R2; it is R3 if it can falsify, suppress, or rewrite material audit evidence.
- Any change to service identity, token validation, secret handling, CI/CD trust, dependency provenance, or production deployment permissions is at least R2; it is R3 if it creates a direct privilege-escalation or trust-boundary bypass.
- Changes with only documentation or test-fixture effects may be R0, but only when they do not alter the meaning of a security policy, a promoted claim, or an operational procedure.

## Required classification record

For material code or policy changes, state in the PR:

- risk profile (R0–R3) and a short rationale;
- minimum Gauntlet level (L1–L4);
- affected Capability Ledger claim IDs;
- invariant IDs, if a critical invariant is touched;
- required evidence and any justified non-applicable checks.

If the change spans multiple profiles, record the highest profile and identify lower-risk subareas only when that distinction helps reviewers. If classification is uncertain, choose the higher profile and ask for review rather than inventing a numeric risk score.
