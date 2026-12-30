# Formal Methods and Specification Approach

[//]: # (owner: Security Architecture)
[//]: # (review_cadence: Per release)
[//]: # (last_reviewed: 2026-12-17)

This document defines how the repository will specify, model, and eventually verify selected critical guarantees. [Critical Domain Invariants](invariants.md) defines what must hold; this document defines how to reason about those guarantees.

The strategy is incremental. Stage 4 establishes precise, reviewable specifications in documentation first. It does not require Lean, another theorem prover, a model checker, or proof automation.

## 1. Assurance claims must remain distinct

A credible assurance argument has three independent layers:

1. **Specification adequacy:** the invariant expresses the intended domain guarantee, identifies its scope, and makes assumptions and exceptions explicit.
2. **Model assurance:** a formal model faithfully represents relevant states, transitions, guards, and environmental assumptions; analysis establishes properties of that model.
3. **Implementation and operational conformance:** code, tests, contracts, configuration, identities, storage permissions, and runtime evidence show that the deployed system conforms to the model's relevant behavior.

A proof establishes a property of the model under its assumptions. It does not by itself prove that Go/PHP code implements the model, dependencies satisfy their contracts, or deployment configuration preserves the assumptions. Do not collapse these layers into a single "formally verified" label.

## 2. Modeling scope and notation

Prefer small, bounded transition systems over models of entire services. A model should name only the state needed to reason about the selected invariant.

For FSM, a model may include:

- authenticated principal and service identity;
- server-owned tenant membership and resolved tenant;
- RBAC/ACL policy and authorization decision;
- logical path, canonical target, configured storage root, and adapter identity;
- upload content identity/version, quarantine state, scanner verdict, and publication state;
- task identity, payload binding, execution attempts, and terminal outcome;
- durable audit events and external-sink delivery state.

A transition system consists of an initial-state predicate, allowed transitions, and a state predicate that must remain true. Model only transitions relevant to the invariant, but include asynchronous and failure transitions when they can affect it.

### Language-neutral temporal notation

When useful, use these conventions in prose or model notes:

- **G(P):** property P holds globally, in every reachable state.
- **X(P):** property P holds in the next state.
- **F(P):** property P eventually holds.
- **P -> Q:** if P holds, Q must also hold.
- **A(x):** an abstract predicate or relation defined by the model.

Use safety properties first. A safety property says that a prohibited state or event never occurs, such as an unauthorized mutation. Liveness properties say that something good eventually happens, such as an accepted task eventually reaching a terminal state. Liveness requires explicit assumptions about fairness, retries, timeouts, dependency availability, and resource bounds. Do not claim unconditional liveness when storage, queues, or scanners may remain unavailable indefinitely.

The notation is explanatory and language-neutral; it does not require a particular temporal logic or tool.

## 3. Modeling workflow

For a selected invariant:

1. **Bound the question.** Identify the guarantee, subsystem boundary, actors, resources, and prohibited outcome. Avoid modeling unrelated application behavior.
2. **Define vocabulary.** Give precise meanings to principal, tenant, operation, target, policy context, object version, task, and outcome as relevant.
3. **Define initial states.** State which inputs are trusted, attacker-controlled, and environmental assumptions.
4. **Enumerate transitions.** Include success, denial, failure, retry, timeout, cancellation, duplicate delivery, replay, and concurrency where relevant.
5. **State the property.** Express the invariant as a state predicate or temporal safety property. Keep liveness separate.
6. **Search for counterexamples.** Attempt tenant substitution, authorization reuse, path escape, stale scan verdict, task replay, partial commit, and audit omission/tampering as applicable.
7. **Review the model.** Challenge whether it omits a state, transition, actor, adapter behavior, or failure mode relevant to the property.
8. **Connect to implementation.** Identify the Go/PHP enforcement point, adapter/contract, executable tests, Capability Ledger claims, and operational assumptions that provide conformance evidence.

A model is not ready for proof merely because it is small or syntactically accepted. Its abstraction boundary and assumptions must be reviewed first.

## 4. Model adversaries and environment honestly

Model untrusted inputs and failure modes explicitly:

- Clients can alter request fields, paths, tenant hints, and upload metadata.
- Queue delivery may be duplicated, delayed, reordered, or unavailable.
- A worker may crash between side effects and status persistence.
- Storage adapters may differ in atomicity, path resolution, and consistency semantics.
- Scanners may time out, fail, return malformed results, or produce a verdict for content that later changes.
- Policy or tenant membership may change while work is queued.
- Audit sinks may be unavailable even when the primary database remains available.

State trusted assumptions explicitly. Examples include cryptographic primitives, identity-provider integrity, database transaction guarantees, storage-provider behavior, scanner authenticity, deployment permissions, and clock properties. An assumption is not proven merely because it appears in the model.

Use assume-guarantee reasoning: state what the environment must provide and what the component guarantees in return. If an environmental assumption cannot be validated or monitored, record it as residual risk rather than silently treating it as fact.

## 5. Safety before liveness

The first formalization should usually address a safety property: no cross-tenant disclosure, no unauthorized side effect, no storage-root escape, no unscanned publication, no false committed-success report, or no silent audit loss.

Model liveness only where the repository can state meaningful conditions such as eventual dependency recovery, fair task scheduling, bounded retries, and cancellation behavior. Separate:

- **Safety:** a bad outcome never occurs.
- **Liveness:** a desired outcome eventually occurs under stated assumptions.
- **Availability/SLO:** a quantitative operational objective, which belongs in service/operations policy and is not implied by a safety proof.

A proof of safety does not establish availability or performance.

## 6. Connecting models to Go/PHP implementation

For every modeled invariant, maintain a reviewable conformance argument. At minimum identify:

| Evidence layer | Required mapping |
| :-- | :-- |
| Domain specification | Stable invariant ID and normative definition in invariants.md |
| Model | State variables, transition guards, assumptions, and property |
| Enforcement point | Go/PHP package, API boundary, worker, or storage adapter responsible for the guarantee |
| Executable evidence | Unit, property/fuzz, contract, integration, acceptance, or failure-injection tests |
| Capability evidence | Relevant CL-### claims and their runnable validation/evidence in the Capability Ledger |
| Operational assumptions | Identity, queue, scanner, database, storage, deployment, and monitoring controls that support the model |

The conformance argument must identify gaps. A test that exercises one example is not proof of all possible behavior; a model that omits a real implementation transition is not a valid model of that implementation. Use property-based, differential, contract, and adversarial tests to challenge the mapping where practical.

Do not copy claim status, test inventories, or findings into a new registry. The Capability Ledger remains the only capability-status and claim-to-evidence source; the Threat Model remains the authoritative threat analysis.

## 7. Tool and proof policy

No theorem prover, model checker, formal language, proof artifact layout, mandatory toolchain, or proof CI gate is selected by this document. Lean is a possible future option, not a current dependency or commitment.

Before proposing a tool, evaluate:

- whether the invariant is stable and the state space is bounded;
- whether the tool can express needed concurrency, failure, and data abstractions;
- proof/model maintenance cost and required expertise;
- how model assumptions and counterexamples will be reviewed;
- how model elements will be connected to Go/PHP code and executable tests;
- reproducibility in local development and CI, including version pinning;
- whether the expected assurance gain justifies long-term ownership.

Do not add formal-methods dependencies or mandatory gates until a separate proposal demonstrates the use case, tool choice, ownership, validation workflow, and maintenance cost.

## 8. Assurance terminology

Use precise status language in PRs and documentation:

- **Specified:** the invariant has a reviewed natural-language definition and explicit scope/assumptions.
- **Modeled:** an abstract formal model exists and has been reviewed against the specification.
- **Model-checked / proved:** a stated property was checked or proved for a named model, tool/version, assumptions, and result.
- **Implementation-correlated:** the model has a documented mapping to enforcement points and relevant executable evidence.
- **Operationally supported:** deployment and runtime controls provide evidence for the model's environmental assumptions.

These statuses are not interchangeable and are not capability-maturity labels. Avoid "formally verified system" unless the scope of the claim, model, proof, implementation correspondence, and operational assumptions are all stated.

## 9. Stage 4 completion criteria

Stage 4 is complete when:

1. Critical domain guarantees have stable IDs and precise, reviewable definitions.
2. Each definition states scope, trusted inputs, required conditions, prohibited outcomes, and important assumptions or open decisions.
3. Initial many-to-many mappings to Capability Ledger claims are present and explicitly described as traceability, not proof coverage.
4. The Threat Model and Capability Ledger remain the single sources of truth for their respective domains.
5. The repository clearly states that no Lean implementation, proof, or proof-enforcement gate is required at this stage.

Formal modeling, proof, and implementation-conformance work are subsequent activities selected by risk and design maturity.

## 10. Stage 6E pilot: upload scan-gate

The first bounded model is documented in [Upload Scan-Gate Model and Implementation Conformance](upload-scan-gate-conformance.md). It selects TLA+/TLC for the finite scan-to-promotion transition system under INV-LIFECYCLE, with INV-MUTATION as a related boundary.

Stage 7A.4 reconciles the bounded model with mandatory scanning, distinct mutable staging/private snapshot identities, full fresh scans on initial upload/restoration/DLQ retry, and local stale-recovery denial. The positive model is accompanied by seven independently weakened negative controls and four non-vacuity reachability witnesses. On pull requests, the CI job runs only when the model, runner, conformance document, or relevant workflow paths change; a separate workflow runs weekly and supports manual dispatch. Both paths are advisory, have a five-minute job timeout, and upload the model log for 30 days. Neither is a required merge check. The conformance argument maps the hardened Go snapshot/stream/publication flow and separately records scanner trust, storage contracts, policy stability, durable recovery and distributed fencing limitations. No implementation proof or claim promotion follows from the model result.

This selection does not make TLA+ the mandatory repository-wide formal method. Future pilots must justify their method and scope independently.
