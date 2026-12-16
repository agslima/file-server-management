<!--
Build an enterprise-credible File Server platform with a PHP control-plane and a Go File Engine, focused on multi-tenant governance (RBAC/authz), auditability, and operational safety.
Progress is only considered “done” when it’s provable via the Capability Ledger (runnable validations + CI regression gates), so the repo functions like a real production platform—not just a demo.
-->

# Roadmap — Staged Milestones

[//]: # (owner: Platform Engineering)
[//]: # (review_cadence: Monthly)
[//]: # (last_reviewed: 2026-12-14)

A product milestone is **complete** only when its stated evidence and documentation criteria are satisfied. For the AI Verification & Governance Initiative below, stage completion additionally requires the explicit exit criteria and evidence recorded in that section.

---

## Product milestone snapshot (last reconciled 2026-02-27)

| Milestone | Status | Ledger evidence |
| :-- | :--: | :-- |
| Milestone 0 — Baseline Integrity | ✅ complete | `CL-011`, `CL-034`, `CL-041` |
| Milestone 1 — Read Path Baseline | ✅ complete | `CL-012` |
| Milestone 2 — Write Path Baseline | ✅ complete | `CL-003`, `CL-004`, `CL-005`, `CL-017`, `CL-020` |
| Milestone 3 — Upload Pipeline | ✅ complete | `CL-025`, `CL-033`, `CL-040` |
| Milestone 4 — Observability & Audit Sink | ✅ complete | `CL-035`, `CL-038`, `CL-039` |
| Milestone 5 — Governance Hardening | ✅ complete | `CL-041` |
| Milestone 6 — Target-State Hardening Promotions | ✅ complete | `CL-042`, `CL-043`, `CL-044`, `CL-045`, `CL-046` |
| Milestone 7 — Production Operations Closure | ✅ complete | `CL-047`, `CL-048`, `CL-049`, `CL-050`, `CL-051`, `CL-052` |
| Milestone 8 — Sustainability & Ownership Resilience | ✅ complete | `CL-053`, `CL-054` |
| Milestone 9 — Productization & Operations Expansion | ✅ complete | `CL-061`, `CL-062`, `CL-063`, `CL-064`, `CL-065`, `CL-066`, `CL-067`, `CL-068` |
| Milestone 10 — Remaining Target-State Closure | 🟡 partially complete | `CL-069`, `CL-070` |
| Milestone 11 — Performance Budgets & Capacity Planning | ✅ complete | `CL-071` |
| Milestone 12 — Continuous Security Posture Hardening | ✅ complete | `CL-072` |
| Milestone 13 — Product UX End-to-End Demo Flows | ✅ complete | `CL-009` |
| Milestone 14 — Cognitive-Load Reduction (Boundaries + Generated Docs + Onboarding) | ✅ complete | `CL-073` |

---

## AI Verification & Governance Initiative

[//]: # (initiative_owner: Engineering Governance)
[//]: # (initiative_review_cadence: Per release)
[//]: # (initiative_last_reviewed: 2026-12-14)

### Purpose and scope

This initiative establishes a high-assurance engineering and verification system for the File Server Management (FSM) repository and its AI-assisted development workflow (Codex, Gemini, Claude). It covers:

- The Gauntlet: cumulative, risk-proportionate verification from fast feedback through behavioral acceptance, adversarial assurance, and bounded formal reasoning.
- Adversarial specifications and testing: negative and abuse-case tests, property-based testing, fuzzing, mutation testing, failure injection, and independent review.
- Formal methods: precise domain invariants, bounded models/proofs where justified, and explicit implementation-conformance evidence.
- AI-agent governance: repository instructions, scoped responsibilities, traceable handoffs, review independence, and human acceptance.
- Evidence governance: a reproducible path from changed code to risk, invariants, verification activities, Capability Ledger claims, and observed results.

This is a verification/governance roadmap, distinct from the product milestones below. It does not replace the product roadmap, Threat Model, ADRs, or subsystem instructions.

### Approved architecture and adoption decisions

| Decision | Agreed direction |
| :-- | :-- |
| Documentation structure | Dedicated documentation under `docs/verification/`; keep root `AGENTS.md` concise and link to canonical policies. |
| Formal invariant strategy | Hybrid: precise language-neutral invariant specifications first; use executable models/proofs selectively for bounded, critical guarantees; always provide separate implementation-conformance evidence. |
| Adoption strategy | Baseline-first and progressive: inventory existing evidence, introduce advisory/report-only automation, measure reliability and maintenance cost, then consider narrowly scoped enforcement. |
| Capability status | `docs/capability-ledger.md` remains the single source of truth for capability claims, runnable validations, execution cadence, and evidence pointers. |
| Threat analysis | `docs/threat-model.md` remains authoritative for threats, assets, and trust boundaries. |
| Formal tool selection | No theorem prover or model checker is selected as a repository-wide standard. Lean remains an option for a justified pilot, not a current dependency or commitment. |

### Status snapshot — 2026-12-14

| Stage | Name | Status | Current evidence / disposition |
| :-- | :-- | :--: | :-- |
| 1 | Baseline audit | ✅ Complete | Existing verification commands, CI workflows, claims, and gaps were inventoried before designing new controls. |
| 2 | Documentation foundation | ✅ Complete | The Gauntlet and risk-profile policies establish how agents select proportionate verification. |
| 3 | Adversarial governance | ✅ Complete | Adversarial review and multi-agent workflow policies define review scope, findings, handoffs, disagreement handling, and human acceptance. |
| 4 | Formal specifications | ✅ Specification baseline complete | Six critical domain invariants and the formal-methods approach are documented. Executable models and proofs are explicitly not complete. |
| 5 | Repository-instruction integration | ✅ Complete | Root/scoped agent instructions and governance references direct agents to the canonical architecture, ledger, and verification policies without duplicating them. |
| 6 | Progressive automation | 🟡 In progress | 6A and 6B are merged. 6C has a report-only planner prototype on the named branch, but PR #446 is closed unmerged and integration/CI acceptance remains outstanding. |

Stage completion is evidence-based. A policy, script, workflow definition, or model file is not proof that the corresponding check executed successfully or that the implementation conforms.

### Stage 1 — Baseline audit

**Goal:** Understand what the repository already verifies and where evidence is missing before introducing new tools.

**Status:** ✅ Complete

**Established outputs**
- Inventory of existing Go, PHP, integration, E2E, security, governance, and CI checks.
- Comparison of documented verification expectations with actual workflow execution.
- Identification of gaps in behavioral acceptance, fuzz/property testing, mutation testing, formal modeling, and risk-to-check selection.

**Exit criterion:** The current verification baseline and material gaps were understood well enough to support a documentation-first design.

### Stage 2 — Documentation foundation

**Goal:** Give agents a stable, discoverable policy for selecting verification appropriate to the change.

**Status:** ✅ Complete

**Canonical outputs**
- `docs/verification/gauntlet.md`
- `docs/verification/risk-profiles.md`
- `docs/verification/README.md`

**Exit criterion:** An agent can identify the minimum cumulative Gauntlet level from the change's risk and can find the applicable evidence expectations without relying on an informal conversation.

### Stage 3 — Adversarial governance

**Goal:** Make critical review, reviewer responsibilities, findings, remediation, and acceptance explicit.

**Status:** ✅ Complete

**Canonical outputs**
- `docs/verification/adversarial-review.md`
- `docs/verification/agent-workflows.md`
- Root and scoped agent instructions that require review and evidence-aware handoffs.

**Exit criterion:** Review scope, specialist triggers, finding severity/disposition, revalidation, reviewer limitations, and human decision ownership are documented. AI-agent diversity is treated as supplementary perspective, not independent human approval.

### Stage 4 — Formal specifications

**Goal:** Define the critical guarantees that verification and any future formal model must preserve.

**Status:** ✅ Specification baseline complete; executable formalization remains future work.

**Canonical outputs**
- `docs/verification/invariants.md`
- `docs/verification/formal-methods.md`

**Initial invariant catalogue**
- `INV-TENANT` — trusted tenant resolution and isolation.
- `INV-AUTHZ` — final authorization before protected effects.
- `INV-PATH` — storage-root and tenant-namespace confinement.
- `INV-LIFECYCLE` — scan-gated upload publication.
- `INV-MUTATION` — exclusive mutation boundary and truthful commit visibility.
- `INV-AUDIT` — attributable, durable, append-only audit evidence.

**Important limitation:** These are normative specifications, not assertions that all six invariants are fully implemented, tested, or formally proved. Several policy and environment assumptions remain open. Formal models must not be built on unresolved semantics.

**Exit criterion:** Critical guarantees, prohibited outcomes, assumptions, boundaries, and initial Capability Ledger mappings are explicit enough to support bounded modeling and implementation-level verification.

### Stage 5 — Repository-instruction integration

**Goal:** Make the verification architecture discoverable to Codex, Gemini, Claude, and human contributors without turning `AGENTS.md` into a duplicate policy manual.

**Status:** ✅ Complete

**Established integration**
- Root and nearest-scope `AGENTS.md` instructions direct agents to the Capability Ledger, subsystem boundaries, and canonical verification documentation.
- The Capability Ledger remains the capability-status and claim-to-evidence authority.
- Verification policy, threat analysis, ADRs, and subsystem instructions retain distinct responsibilities.
- Agent workflows require explicit implementation, review, verification, documentation, and human-acceptance handoffs.

**Exit criterion:** Agents can discover the applicable architecture and verification rules from repository entry points, while detailed policies remain in their dedicated documents.

### Stage 6 — Progressive automation

**Goal:** Turn the documented verification requirements into reproducible, traceable evidence without creating duplicate CI jobs, premature merge gates, or unmaintainable formal machinery.

**Status:** 🟡 In progress

Stage 6 is intentionally progressive. Its sub-stages below record the current execution sequence and proposed remaining work; they do not imply that every future sub-stage was part of the original stage definition.

#### Stage 6A — Automation baseline reconciliation

**Status:** ✅ Complete — PR #438 merged (2026-12-12).

**Scope and outcome**
- Reconcile the Gauntlet policy against actual workflows and jobs.
- Identify automated, diagnostic, advisory, periodic, manual, partial, and unsupported verification activities.
- Connect existing execution evidence to relevant Capability Ledger claims and invariant domains.
- Avoid creating duplicate workflows or implying that a ledger command runs on every PR.

**Exit criterion:** The existing automation baseline and its evidence/coverage limitations are documented and traceable.

#### Stage 6B — Targeted adversarial automation

**Status:** ✅ Complete for the approved pilot scope — PR #439 merged (2026-12-14).

**Scope and outcome**
- Establish targeted Go fuzz/property-testing workflows for selected critical boundaries.
- Evaluate mutation testing with Gremlins and remediate actionable test gaps in the pilot scope.
- Reproduce the mutation campaign three times and investigate timed-out mutants.
- Add focused negative, replay/duplicate-delivery, concurrency, or failure-path tests where the pilot exposed gaps.
- Keep mutation campaigns advisory until their runtime, stability, and maintenance cost justify enforcement.

**Recorded pilot evidence**
- The internal authorization mutation pilot was reproducible across three runs.
- The final reported run contained 14 mutants: 11 killed, 0 lived, 0 uncovered, 0 timed out, and 3 not viable.
- The pilot is scoped evidence for the tested package and operators; it is not a repository-wide mutation score or proof of all authorization behavior.
- Fuzzing and mutation evidence remain bounded to their documented targets and execution cadence.

**Exit criterion:** The approved pilot is reproducible, actionable survivors/gaps have been triaged, and its limitations and advisory status are explicit.

#### Stage 6C — Risk-driven verification planning

**Status:** 🟡 Prototype exists; not integrated.

**Current work**
- A deterministic planner prototype exists on branch `stage-6c-risk-driven-verification`.
- PR #446 (`feat(verification): add report-only risk-driven planner`) is closed without merge. Do not treat its contents as part of `main` or as an accepted repository control until they are reviewed, validated, and integrated.
- The prototype maps changed paths to risk profiles (R0–R3), cumulative Gauntlet levels (L1–L4), invariant candidates, and verification activities.
- Its policy is additive: the highest applicable risk wins, mapped requirements are unioned, and unknown or catch-all-only paths fall back conservatively to R3/L4.
- The intended CI integration is report-only and must remain outside required merge-gate dependencies during the observation period.

**Remaining steps**
1. Reconcile the branch prototype with the current `main` state and inspect the complete diff; do not assume the closed PR's checks are current or successful.
2. Verify the planner and adversarial unit tests locally and in a fresh CI run; inspect both JSON and Markdown artifacts from representative PR diffs.
3. Audit path mappings against the current repository layout, invariant catalogue, verification activity catalogue, and actual workflow/job identifiers.
4. Compare planned activities with actual CI outcomes across multiple representative PRs; record false positives, false negatives, unmapped paths, and unavailable evidence.
5. Correct policy/schema/test defects and update the Capability Ledger only if a durable capability claim and runnable validation are justified.
6. Submit a reviewed replacement/reopened change when ready. Keep the planner advisory; do not change branch protection or required checks as part of this step.

**Exit criterion:** The planner is integrated, deterministic, tested, explainable, and shown to produce useful risk/invariant/check recommendations across representative changes. Its output remains clearly distinguished from proof that checks executed.

#### Stage 6D — Behavioral acceptance automation pilot

**Status:** ⬜ Not started / not yet scoped.

**Goal:** Close the gap between existing integration/E2E coverage and explicit behavior-oriented acceptance specifications.

**Proposed work**
- Inventory existing Go, PHP, API-contract, integration, and E2E scenarios before selecting a framework.
- Determine whether Gherkin adds traceability/readability beyond the current tests; do not introduce a BDD framework solely to satisfy a tool checklist.
- Select one bounded cross-service workflow and express its actor, preconditions, observable outcomes, and failure/denial behavior as acceptance criteria.
- Evaluate candidate Go/PHP BDD tooling only after the scenario and maintenance model are clear.
- Link scenarios to relevant invariant IDs, Capability Ledger claims, and existing tests; avoid duplicate test suites.

**Exit criterion:** At least one useful acceptance slice is reproducible and traceable, or a documented decision explains why the existing test style is preferable and what acceptance gap remains.

#### Stage 6E — Formal-model pilot and implementation conformance

**Status:** ⬜ Not started / not yet scoped.

**Goal:** Model one stable, high-value invariant and establish a credible connection between the model and Go/PHP behavior.

**Proposed work**
1. Resolve the policy decisions that affect the selected invariant before encoding them as model assumptions.
2. Choose one bounded invariant based on risk, state-space size, implementation leverage, and ability to validate assumptions.
3. Evaluate a suitable formal method (for example, a state-machine/model checker or Lean for proof-oriented domain properties); do not assume Lean is automatically the best fit.
4. Define model states, transitions, safety/liveness properties, assumptions, and counterexample review.
5. Map model elements to the enforcing Go/PHP boundary, tests, contracts, and Capability Ledger claims.
6. Use property-based or differential tests to challenge implementation-to-model correspondence where practical.
7. Keep model execution advisory until reproducibility, ownership, and maintenance costs are demonstrated.

**Exit criterion:** One bounded model has reviewed assumptions and reproducible analysis, with an explicit implementation-conformance argument and recorded limitations. A proof of a model must not be represented as proof of production code.

#### Stage 6F — Evidence reconciliation and selective enforcement

**Status:** ⬜ Not started / proposed.

**Goal:** Decide which risk-selected checks are mature enough for blocking enforcement and close the traceability loop.

**Proposed work**
- Reconcile planner recommendations, actual workflow/job results, manual reviews, and artifacts.
- Identify checks that are reliable, deterministic, maintainable, and materially reduce risk.
- Define ownership, failure handling, timeout policy, rerun policy, and evidence retention for any candidate gate.
- Promote only narrowly scoped checks through a separately reviewed governance change.
- Keep expensive fuzzing, mutation campaigns, model checking, and formal proofs on an explicit cadence where per-PR execution is unjustified.
- Ensure the Capability Ledger describes actual validation commands and execution cadence accurately.

**Stage 6 exit criteria**
1. Existing and newly adopted verification activities are mapped to risk profiles, invariant domains, and relevant Capability Ledger claims.
2. Selected automation produces reproducible evidence tied to the tested commit.
3. Behavioral and adversarial evidence covers the critical paths selected for the current baseline; known gaps are explicitly tracked.
4. At least one formal-model pilot has either produced a reviewed model-to-implementation conformance argument or resulted in a documented, evidence-based decision to defer formalization.
5. CI enforcement is limited to checks whose reliability and maintenance costs are understood and whose scope is justified.
6. No planner recommendation is mistaken for an executed check, no model proof is mistaken for implementation proof, and no policy document is mistaken for implemented capability.

### Future stages — not yet scoped

The following areas remain within the broader blueprint objective but have not been designed as committed stages. They are placeholders for later planning, not approved implementation commitments.

| Future area | Possible direction | Status |
| :-- | :-- | :-- |
| Cross-language behavioral conformance | Differential/contract testing of shared API, authorization, task, and error semantics across Laravel/PHP and Go. | Not yet scoped |
| Advanced program analysis | Evaluate targeted dynamic analysis, symbolic execution, SMT-backed checks, and additional static-analysis rules for specific high-risk boundaries. | Not yet scoped |
| Formal assurance expansion | Decide whether further Lean proofs, model checking, refinement relations, or proof-carrying specifications provide sufficient incremental value. | Not yet scoped |
| Adversarial campaign operations | Define recurring red-team campaigns, test-case curation, corpus management, regression promotion, and ownership. | Not yet scoped |
| AI-agent assurance evaluation | Evaluate agent-generated change quality, instruction adherence, evidence accuracy, reviewer effectiveness, and regression rates using controlled tasks. | Not yet scoped |
| Verification evidence operations | Consider durable evidence retention, trend reporting, periodic assurance reviews, and ownership/SLOs for verification infrastructure. | Not yet scoped |

### Open decisions and roadmap maintenance

The following items must be resolved as the corresponding work is planned; they do not invalidate the documentation baseline:

1. **Stage 6C integration:** PR #446 is closed unmerged. Confirm whether its branch is to be revived or replaced, then require fresh review and CI evidence before calling 6C integrated.
2. **Planner mapping governance:** Define who owns path-rule updates, how new repository areas are detected, and how false-positive/false-negative classifications are reviewed.
3. **Behavioral acceptance approach:** Select a pilot scenario before choosing Gherkin tooling; decide whether BDD adds value over existing tests.
4. **Formal pilot selection:** Resolve the open queued-authorization consistency decision in `INV-AUTHZ` before modeling queued-work authorization. For other candidates, clarify storage adapter/symlink/TOCTOU assumptions, duplicate-delivery/idempotency semantics, upload content-to-scan-verdict binding, and audit durability guarantees as applicable.
5. **Formal tooling:** Choose Lean, a model checker, another specification technique, or a documented deferral only after evaluating the chosen invariant and its state space.
6. **Enforcement policy:** Define the observation period and acceptance criteria for promoting any advisory check to a required gate. No global coverage or mutation threshold is approved by the current policy.
7. **Evidence ownership:** Confirm who maintains the verification activity catalogue, CI mapping, and periodic campaigns as the repository and contributor base grow.

Review this roadmap at each material stage transition and at least once per release. Update status only when the exit criteria have supporting repository evidence. Do not copy detailed claim status or test inventories here; link to the Capability Ledger and canonical verification documents instead.

---

## Milestone 0 — Baseline Integrity (1–2 weeks)

**Goal:** Lock down the smallest stable baseline and prevent doc/runtime drift.

**Status:** ✅ complete

**Completion criteria**

1. CI gates baseline tests with no bypasses.
2. `docs/capability-ledger.md` includes runnable checks for all baseline claims.
3. Doc-drift check is green in CI.
4. README lists only baseline-validated capabilities; target-state is labeled.

---

## Milestone 1 — Read Path Baseline (2–4 weeks)

**Goal:** Deliver a minimal, validated read/list flow.

**Status:** ✅ complete

**Completion criteria**

1. Implement gRPC read/list endpoint with File Engine final authz enforcement.
2. Integration test proves read/list behavior and authz rejection.
3. Docs updated in the same PR (`README.md`, `docs/api-reference.md`, ledger claim).
4. Demo evidence: CLI or gRPC transcript in PR description.

---

## Milestone 2 — Write Path Baseline (4–6 weeks)

**Goal:** Harden the async create-folder flow as a stable reference slice.

**Status:** ✅ complete

**Completion criteria**

1. Async create-folder passes integration tests with task status persistence + audit events.
2. Basic performance guardrail (timeouts/retry behavior) documented.
3. Docs updated in the same PR; ledger claim updated if needed.
4. Demo evidence: integration test output excerpt.

---

## Milestone 3 — Upload Pipeline (6–10 weeks)

**Goal:** Introduce quarantine → scan → promote for uploads.

**Status:** ✅ complete

**Completion criteria**

1. Integration test covers clean + quarantined paths.
2. Metrics/logs for scan duration and verdict emitted.
3. Docs updated in the same PR (`README.md`, `docs/api-reference.md`, threat model notes).
4. Demo evidence: scripted scenario output.

---

## Milestone 4 — Observability & Audit Sink (10–12 weeks)

**Goal:** Close the loop on operational visibility and audit durability.

**Status:** ✅ complete

**Completion criteria**

1. OTEL export wired for API + worker (basic traces).
2. External audit sink integration with minimal validation.
3. Docs and ledger updated in the same PR.
4. Demo evidence: trace + sink output excerpt.

---

## Milestone 5 — Governance Hardening (12–16 weeks)

**Goal:** Prevent regressions and reduce operational risk.

**Status:** ✅ complete

**Completion criteria**

1. Doc ownership metadata added to key docs.
2. Quarterly alignment review cadence documented.
3. Architecture conformance checks in CI (proto sync, endpoint inventory).

---

## Milestone 6 — Target-State Hardening Promotions (16–24 weeks)

**Goal:** Convert currently documented target-state controls into baseline-validated capabilities.

**Status:** ✅ complete

**Completion evidence**

1. Enterprise identity integration promotion completed (`CL-042`) with deterministic, CI-gated OIDC validation.
2. Upload operational hardening baseline completed (`CL-043`).
3. Observability/alertability hardening baseline completed (`CL-044`).
4. Storage parity hardening baseline completed (`CL-045`).
5. Governance controls baseline completed (`CL-046`).

**Completion criteria**

1. Enterprise identity integration (`CL-042`) is baseline-validated and CI-gated.
2. Hardening controls for upload/observability/storage/governance are promoted with claim IDs and runnable validations.
3. Remaining production rollout tasks are tracked in the next milestone.

---

## Milestone 7 — Production Operations Closure (24–32 weeks)

**Goal:** Close remaining production-grade gaps after baseline promotion work.

**Status:** ✅ complete

**Current progress**

1. Upload API contract promotion is baseline-validated (`CL-047`).
2. OTEL production deployment hardening checks/drills are baseline-validated (`CL-048`).
3. Governance next-step control-plane baseline is validated (`CL-049`).

**Completion criteria**

1. Real paging-provider delivery is validated in production-like drills (beyond simulated/exporter-down drills) with deterministic verification output.
2. Upload/scanner operational alerting and runbook ownership are finalized (SLO thresholds, on-call ownership, escalation mapping).
3. `docs/capability-ledger.md`, `README.md`, and `docs/roadmap-ledger-gap-analysis.md` remain synchronized whenever production rollout controls are promoted.

---

## Milestone 8 — Sustainability & Ownership Resilience (32–40 weeks)

**Goal:** Reduce operational concentration risk and stabilize long-horizon governance.

**Status:** ✅ complete

**Completion criteria**

1. Branch-protection mapping is documented (always-required checks vs path-scoped checks) and referenced from governance docs.
2. Named backup maintainers are assigned for each core capability domain (security/platform/backend/data-plane) and reflected in ownership docs.
3. Sustainability metrics are tracked at release cadence and exported as markdown artifact for PR/release notes.
4. Quarterly alignment checklist generation is automated via script-backed issue body generation.
5. Bus-factor drill path is scripted: baseline checks, production hardening drill, secrets rotation drill, and DLQ restore drill.

---

## Milestone 9 — Productization & Operations Expansion (40–52 weeks)

**Goal:** Expand mutation/governance/operability surface and reduce maintenance cost with claim-backed controls.

**Status:** ✅ complete

**Completion evidence**

All items below map to `docs/capability-ledger.md` claims with runnable validation commands and PASS status.

1. Maintenance-cost reduction baseline with docs-as-code artifact generation and single entrypoint enforcement (`CL-061`).
2. Scale/fairness enterprise controls (fairness throttles, queue backpressure, tenant usage/cost reporting, load profiles) (`CL-062`).
3. Multi-tenant compliance and access-review export/report contract (`CL-064`).
4. API/SDK productization guardrails (versioning policy + thin SDK layers + compatibility fixtures) (`CL-065`).
5. Enterprise readiness v2 durability/integrity controls with recovery drills (`CL-063`).
6. Async mutation expansion beyond create-folder across move/delete/restore and related contracts (`CL-066`..`CL-068`).

---

## Milestone 10 — Remaining Target-State Closure (52–64 weeks)

**Goal:** Close the final ledger-documented target-state gaps.

Milestone 10 is the closure/hardening follow-up to **Milestone 9 — Productization & Operations Expansion**, focused on the incremental closure controls beyond Milestone 9's productization evidence.

**Status:** 🟡 partially complete

**Completion evidence**

Deployment realism controls are baseline-validated (`CL-070`). Human-resilience
ownership metadata is documented, but independent reviewer continuity is not
implemented and remains deferred until the first independent contributor joins
(`CL-069`).

---

## Milestone 11 — Performance Budgets & Capacity Planning (64–68 weeks)

**Goal:** Enforce latency/error budgets and reproducible hot-path profiling.

**Status:** ✅ complete

**Completion evidence**

Both checks align to capability-ledger `CL-071` evidence with runnable validation commands and PASS status.

1. k6 smoke/soak budget enforcement and investigation policy are baseline-validated (`CL-071`).
2. Hot-path pprof capture workflow is script-reproducible (`CL-071`).

---

## Milestone 12 — Continuous Security Posture Hardening (68–72 weeks)

**Goal:** Keep security posture continuously reviewable with deterministic checks and drills.

**Status:** ✅ complete

**Completion evidence**

Both controls map to capability-ledger `CL-072` with runnable validation commands and PASS status.

1. Threat-model diff prompt automation and focused negative regression suite are baseline-validated (`CL-072`).
2. Supply-chain checks and secret-rotation continuity drill expansion are baseline-validated (`CL-072`).

---

## Milestone 13 — Product UX End-to-End Demo Flows (72–74 weeks)

**Goal:** Demonstrate product and operator flows end-to-end in a runnable thin client.

**Status:** ✅ complete

**Completion evidence**

1. Frontend thin-client demo covers product UX (login, tenant, folder, upload, mutations) and operator UX (DLQ/retry, cleanup, effective policy, drift, evidence pointers) (`CL-009`).
2. Deterministic `scripts/e2e/demo_5_minute.sh --mode=mock` narrative is available for repeatable demos (`CL-009`).

---

## Milestone 14 — Cognitive-Load Reduction (Boundaries + Generated Docs + Onboarding) (74–78 weeks)

**Goal:** Keep contributor velocity high through enforceable boundaries, generated docs, and one-command onboarding/demo.

**Status:** ✅ complete

**Completion evidence**

1. Architecture conformance boundary enforcement is expanded and validated in guardrail scripts (`CL-073`).
2. Generated docs include endpoint inventory, SDK examples inventory, and governance policy schema docs (`CL-073`).
3. One-command onboarding + demo (`make bootstrap && make demo`) produces deterministic output and evidence links (`CL-073`).

---

## PR Policy (Applies to All Milestones)

1. Tests: include exact commands and output summary.
2. Demo evidence: transcript or screenshot in PR description.
3. Docs: README + relevant docs updated in same PR.
4. Capability ledger updated with claim ID + runnable validation.
