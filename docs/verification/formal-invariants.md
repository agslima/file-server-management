# Hybrid Formal-Invariant Strategy

[//]: # (owner: Security Architecture)
[//]: # (review_cadence: Per release)
[//]: # (last_reviewed: 2026-12-11)

Formal methods are reserved for a small set of security- and integrity-critical properties where a precise state model can reduce ambiguity. The strategy is hybrid: executable tests establish implementation behavior; formal models reason about the invariant and its state transitions; separate conformance evidence connects the model to the Go/PHP implementation.

## What formal reasoning can and cannot establish

A proof establishes a property of the formal model under its stated assumptions. It does not automatically prove that production Go or PHP code implements that model, that dependencies behave as assumed, or that deployment configuration preserves the property.

A credible assurance argument therefore has three distinct parts:

1. **Model correctness:** the invariant is precisely stated and the model's assumptions are explicit; proof or model checking explores the relevant state space.
2. **Implementation conformance:** tests, code-level review, contract checks, and (where available) refinement/conformance arguments show that the implementation preserves the modeled transitions and guards.
3. **Operational validity:** configuration, identity, storage permissions, deployment boundaries, and runtime evidence support the assumptions used by the model.

Do not collapse these into a single "formally verified" label.

## Candidate invariant catalogue

These are candidate properties to formalize when the relevant design is stable and the model has a bounded, reviewable scope. They are not claims that a proof or enforcement mechanism currently exists.

| ID | Invariant | Intended property | Related ledger claims (initial mapping) |
| :-- | :-- | :-- | :-- |
| **INV-TENANT** | Tenant isolation | An operation's resolved tenant scope comes from trusted server-side identity/mapping; a request cannot select or escape into another tenant's namespace. | CL-012, CL-042, CL-046, CL-055, CL-064, CL-066–CL-068 |
| **INV-AUTHZ** | Final authorization | Every protected read or mutation is authorized at the File Engine execution boundary against the resolved tenant and applicable RBAC/ACL/governance policy before side effects occur. | CL-012, CL-014, CL-015, CL-033, CL-046, CL-055, CL-067 |
| **INV-PATH** | Storage namespace confinement | Every resolved storage path remains beneath its configured tenant/root boundary, including normalization and symlink-sensitive cases. | CL-012, CL-015, CL-025, CL-037, CL-045, CL-059, CL-063 |
| **INV-LIFECYCLE** | Upload lifecycle safety | An object is not promoted to its final location unless the required scan verdict and policy conditions are satisfied; failure/unknown verdicts do not become clean. | CL-025, CL-033, CL-040, CL-043, CL-047 |
| **INV-MUTATION** | Mutation ownership and atomicity | Filesystem mutations are performed only by the File Engine, and protected transitions do not expose partial or unauthorized final state. | CL-025, CL-037, CL-045, CL-055, CL-066–CL-068 |
| **INV-AUDIT** | Audit attribution and integrity | Material operations retain actor, tenant, action, correlation, and outcome evidence; protected audit history cannot be silently rewritten by the application identity. | CL-022, CL-032, CL-035, CL-046, CL-056, CL-064, CL-066–CL-068 |

The mapping is a starting point, not proof coverage. A claim may relate to more than one invariant; an invariant may span multiple claims. Update the mapping when claim scope or architecture changes.

## Modeling guidance

- Prefer small transition systems with explicit states, guards, actors, and side effects over modeling entire services.
- Define safety properties first (something bad never happens), then liveness properties only where fairness, retries, timeouts, and environmental assumptions can be stated honestly.
- Model deny-by-default and failure/unknown states explicitly; do not model only successful paths.
- Include asynchronous boundaries, retries, idempotency, replay, and concurrent transitions when they affect the invariant.
- Keep environmental assumptions visible: trusted identity provider, storage semantics, database transaction guarantees, queue delivery model, scanner verdict integrity, and deployment permissions.
- Seek counterexamples for invalid transitions and boundary violations, not only proofs of intended flows.

## Deferred implementation

This repository does not yet mandate a theorem prover, model checker, formal specification language, proof artifact layout, or proof CI gate. No Lean proof or implementation-conformance claim is introduced by this policy PR. L4 can currently be supported by a documented invariant argument, adversarial tests, and implementation-conformance review; an actual formal proof is a targeted future enhancement, not an automatic merge prerequisite.

The first formalization should be selected by a concrete risk review, kept narrowly scoped, and accompanied by a plan for linking the model to executable tests and implementation behavior. A model without conformance evidence must not be represented as proof of the deployed system.
