<!--
Build an enterprise-credible File Server platform with a PHP control-plane and a Go File Engine, focused on multi-tenant governance (RBAC/authz), auditability, and operational safety.
Progress is only considered “done” when it’s provable via the Capability Ledger (runnable validations + CI regression gates), so the repo functions like a real production platform—not just a demo.
-->

# Roadmap — Staged Milestones

[//]: # (owner: Platform Engineering)
[//]: # (review_cadence: Monthly)
[//]: # (last_reviewed: 2026-12-20)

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
| [Milestone 15 — Durable mutation coordination across File Engine processes](#milestone-15--durable-mutation-coordination) | Proposed next architectural milestone | Related claims `CL-043`, `CL-055`, `CL-068`, `CL-076`, `CL-079`. Cross-process coordination and scan recovery after restart remain unverified. |

---

## AI Verification & Governance Initiative

[//]: # (initiative_owner: Engineering Governance)
[//]: # (initiative_review_cadence: Per release)
[//]: # (initiative_last_reviewed: 2026-12-20)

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

### Status snapshot — 2026-12-20

| Stage | Name | Status | Current evidence / disposition |
| :-- | :-- | :--: | :-- |
| 1 | Baseline audit | ✅ Complete | Existing verification commands, CI workflows, claims, and gaps were inventoried before designing new controls. |
| 2 | Documentation foundation | ✅ Complete | The Gauntlet and risk-profile policies establish how agents select proportionate verification. |
| 3 | Adversarial governance | ✅ Complete | Adversarial review and multi-agent workflow policies define review scope, findings, handoffs, disagreement handling, and human acceptance. |
| 4 | Formal specifications | ✅ Specification baseline complete | Six critical domain invariants and the formal-methods approach are documented. Executable models and proofs are explicitly not complete. |
| 5 | Repository-instruction integration | ✅ Complete | Root/scoped agent instructions and governance references direct agents to the canonical architecture, ledger, and verification policies without duplicating them. |
| 6 | Progressive automation | ✅ Acceptance demonstrated | 6A–6E are complete for their approved scopes. Both 6F post-merge acceptance scenarios are evidenced; closure takes effect on merge of the evidence reconciliation PR with mandatory checks satisfied. |

Stage completion is evidence-based. A policy, script, workflow definition, or model file is not proof that the corresponding check executed successfully or that the implementation conforms.

### Stage 1 — Baseline audit

**Goal:** Understand what the repository already verifies and where evidence is missing before introducing new tools.

**Status:** ✅ Complete

**Established outputs:**

- Inventory of existing Go, PHP, integration, E2E, security, governance, and CI checks.
- Comparison of documented verification expectations with actual workflow execution.
- Identification of gaps in behavioral acceptance, fuzz/property testing, mutation testing, formal modeling, and risk-to-check selection.

**Exit criterion:** The current verification baseline and material gaps were understood well enough to support a documentation-first design.

### Stage 2 — Documentation foundation

**Goal:** Give agents a stable, discoverable policy for selecting verification appropriate to the change.

**Status:** ✅ Complete

**Canonical outputs:**

- `docs/verification/gauntlet.md`
- `docs/verification/risk-profiles.md`
- `docs/verification/README.md`

**Exit criterion:** An agent can identify the minimum cumulative Gauntlet level from the change's risk and can find the applicable evidence expectations without relying on an informal conversation.

### Stage 3 — Adversarial governance

**Goal:** Make critical review, reviewer responsibilities, findings, remediation, and acceptance explicit.

**Status:** ✅ Complete

**Canonical outputs:**

- `docs/verification/adversarial-review.md`
- `docs/verification/agent-workflows.md`
- Root and scoped agent instructions that require review and evidence-aware handoffs.

**Exit criterion:** Review scope, specialist triggers, finding severity/disposition, revalidation, reviewer limitations, and human decision ownership are documented. AI-agent diversity is treated as supplementary perspective, not independent human approval.

### Stage 4 — Formal specifications

**Goal:** Define the critical guarantees that verification and any future formal model must preserve.

**Status:** ✅ Specification baseline complete; executable formalization remains future work.

**Canonical outputs:**

- `docs/verification/invariants.md`
- `docs/verification/formal-methods.md`

**Initial invariant catalogue:**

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

**Established integration:**

- Root and nearest-scope `AGENTS.md` instructions direct agents to the Capability Ledger, subsystem boundaries, and canonical verification documentation.
- The Capability Ledger remains the capability-status and claim-to-evidence authority.
- Verification policy, threat analysis, ADRs, and subsystem instructions retain distinct responsibilities.
- Agent workflows require explicit implementation, review, verification, documentation, and human-acceptance handoffs.

**Exit criterion:** Agents can discover the applicable architecture and verification rules from repository entry points, while detailed policies remain in their dedicated documents.

### Stage 6 — Progressive automation

**Goal:** Turn the documented verification requirements into reproducible, traceable evidence without creating duplicate CI jobs, premature merge gates, or unmaintainable formal machinery.

**Status:** ✅ Acceptance demonstrated for the approved scope; closure on merge of the Stage 6F evidence record after mandatory final checks.

Stage 6 is intentionally progressive. Sub-stages 6A–6F have been implemented and merged for their approved scopes. Both post-merge path-selection acceptance scenarios are now evidenced below; closure takes effect when the Stage 6F evidence reconciliation PR merges with mandatory final checks satisfied. Future verification areas remain unscoped and are not prerequisites for this stage's defined exit criteria.

#### Stage 6A — Automation baseline reconciliation

**Status:** ✅ Complete — PR #438 merged (2026-12-12).

**Scope and outcome:**

- Reconcile the Gauntlet policy against actual workflows and jobs.
- Identify automated, diagnostic, advisory, periodic, manual, partial, and unsupported verification activities.
- Connect existing execution evidence to relevant Capability Ledger claims and invariant domains.
- Avoid creating duplicate workflows or implying that a ledger command runs on every PR.

**Exit criterion:** The existing automation baseline and its evidence/coverage limitations are documented and traceable.

#### Stage 6B — Targeted adversarial automation

**Status:** ✅ Complete for the approved pilot scope — PR #439 merged (2026-12-14).

**Scope and outcome:**

- Establish targeted Go fuzz/property-testing workflows for selected critical boundaries.
- Evaluate mutation testing with Gremlins and remediate actionable test gaps in the pilot scope.
- Reproduce the mutation campaign three times and investigate timed-out mutants.
- Add focused negative, replay/duplicate-delivery, concurrency, or failure-path tests where the pilot exposed gaps.
- Keep mutation campaigns advisory until their runtime, stability, and maintenance cost justify enforcement.

**Recorded pilot evidence:**

- The internal authorization mutation pilot was reproducible across three runs.
- The final reported run contained 14 mutants: 11 killed, 0 lived, 0 uncovered, 0 timed out, and 3 not viable.
- The pilot is scoped evidence for the tested package and operators; it is not a repository-wide mutation score or proof of all authorization behavior.
- Fuzzing and mutation evidence remain bounded to their documented targets and execution cadence.

**Exit criterion:** The approved pilot is reproducible, actionable survivors/gaps have been triaged, and its limitations and advisory status are explicit.

#### Stage 6C — Risk-driven verification planning

**Status:** ✅ Complete — PR #446 merged (2026-12-16); mapping/evidence reconciliation in PR #477 (2026-12-19).

**Scope and outcome:**

- Integrated the deterministic, report-only planner and machine-readable path-to-risk/invariant/check mapping.
- The planner resolves the highest applicable risk, unions mapped invariant/activity recommendations, classifies rename/delete paths, and uses a conservative R3/L4 fallback for unmapped or catch-all-only paths.
- CI publishes planner recommendations separately from actual workflow outcomes; the planner is not an authorization engine, job selector, or merge gate.
- Representative PR audits identified mapping false negatives. PR #477 corrected the `scripts/e2e/**` and `scripts/verification/**` mappings, added formal-model activity catalog coverage, and added workflow-alignment regression tests.

**Known limitation:**

- Path mapping is a recommendation aid and cannot infer semantic impact. Human review must correct invariant assessment where code-level effects exceed path-based mapping. The two controlled post-merge path-selection scenarios remain tracked under Stage 6F.

**Exit criterion:** The planner is integrated, deterministic, tested, explainable, and compared with representative workflow outcomes; its output remains clearly distinguished from proof that checks executed.

#### Stage 6D — Behavioral acceptance automation pilot

**Status:** ✅ Complete for the selected upload-lifecycle slice — PR #465 merged (2026-12-17).

**Scope and outcome:**

- Inventoried Go, PHP, API-contract, integration, and cross-service E2E coverage before selecting tooling.
- Added a traceable Gherkin-style acceptance contract for clean publication, infected-upload denial, and idempotent completion replay.
- Reused the existing Compose-backed `scripts/e2e/upload_lifecycle.sh` and focused Go tests as executable evidence; no separate Godog/Behat runner was adopted because it would duplicate the current orchestration without materially increasing coverage.
- Mapped the acceptance behaviors to CL-047 and supporting upload claims, plus INV-LIFECYCLE and INV-MUTATION.

**Known limitation:**

- The selected slice does not claim to validate a general interactive end-user identity or full multi-tenant authorization matrix. Its scope and assumptions are explicit in `docs/verification/behavioral-acceptance.md`.

**Exit criterion:** One useful acceptance slice is reproducible and traceable, with an evidence-based decision not to add a second BDD runner.

#### Stage 6E — Formal-model pilot and implementation conformance

**Status:** ✅ Complete for one bounded model pilot — PR #475 merged (2026-12-18).

**Scope and outcome:**

- Selected TLA+/TLC for the INV-LIFECYCLE scan-to-promotion safety question.
- The original bounded model completed without invariant violations and its negative control produced the expected stale-verdict counterexample. The Stage 7A.4 revision adds seven fault controls and four reachability witnesses; hosted results are recorded in the [conformance document](verification/upload-scan-gate-conformance.md).
- Added a Go/PHP implementation-conformance map covering enforcement points, existing executable evidence, deployment assumptions, and residual gaps.
- Kept model execution advisory; no formal proof or model result is represented as proof of production implementation correctness.

**Known limitations:**

- Stage 7A.2 made clean scans mandatory at File Engine API startup, including when `UPLOAD_REQUIRE_CLEAN_SCAN` is unset. The scanner interface still lacks a binding between the verdict and a digest or immutable content version.
- Storage adapter atomicity/crash recovery, scanner authenticity, policy changes, and automated differential model-to-code conformance remain outside the pilot.

**Exit criterion:** One bounded model has reproducible positive/negative analysis, a documented implementation-conformance argument, and explicit limitations.

#### Stage 6F — Evidence reconciliation and selective enforcement

**Status:** ✅ Both controlled post-merge acceptance scenarios demonstrated; closure on merge of the evidence record after mandatory final checks.

**Merged scope and outcome:**

- PR #477 reconciled planner mappings with actual E2E/formal-model workflow triggers, added regression tests, and corrected verification evidence cadence/ownership/retention documentation.
- PR #479 introduced conditional verification-policy validation inside the aggregate PR Merge Gate. PR #485 integrated that change into `main` on 2026-12-20.
- The active `branch-rules` ruleset (ID `11270237`) was checked after the update: its eight required status contexts and integration IDs exactly match `.github/rulesets/branch-rules.json`; the five redundant individual CI contexts are absent. Other branch controls remain enabled.
- The planner, fuzzing, mutation analysis, and formal model remain advisory where documented; no universal coverage or mutation threshold was introduced.
- CI policy validation checks the versioned manifest and documentation contract, and the aggregate gate requires a successful policy-validation result only when verification-policy paths change.

**Post-merge acceptance evidence (reviewed 2026-12-31 UTC):**

1. **Documentation-only PR — observed:** [PR #553](https://github.com/agslima/file-server-management/pull/553), initial head `4ed5da60c302ffa6ccf32127d1ca494076e8cfd6`, tested merge `611b19b7807596c2581706fc6592a86a97a62034` into base `7925063e693114b5f29818a102f2fe7348a7695b`, [CI run 53059417475](https://github.com/agslima/file-server-management/actions/runs/53059417475) (2027-01-01 UTC / 2026-12-31 São Paulo). Change Detection, [Verification Policy Validation](https://github.com/agslima/file-server-management/actions/runs/53059417475/job/164300601393), Doc Drift Check (164300601355), Ledger Baseline Gate (164300601261), Pre-E2E Gate (164301971632) and [PR Merge Gate](https://github.com/agslima/file-server-management/actions/runs/53059417475/job/164302126344) succeeded. All eight required check contexts succeeded on the initial head with exact integration IDs (CodeQL 57789; other seven 15368). Dedicated backend/frontend/File Engine component jobs and all three E2E jobs (OIDC, CL-020, upload lifecycle) skipped as inapplicable; the curated ledger baseline still ran. Aggregate gate log confirms `CHANGED_VERIFICATION_POLICY: true`, `VERIFICATION_POLICY_RESULT: success` and the three E2E results skipped. Planner artifact 18368267701 recommends R3/L4, incomplete invariant assessment across the two mutation reports and roadmap; semantic review confirms evidence-only changes, normative invariants unchanged. Advisory model job 164300601608 repeated all controls and [mutation run 53059417460](https://github.com/agslima/file-server-management/actions/runs/53059417460) repeated the same classifications on the tested merge; all six source artifacts inspected (see PR evidence). These are results for the original eight-file documentation-only revision, not a claim that later commits have already passed CI. The final evidence-only commit must itself satisfy all required checks before merge.
2. **File Engine PR — observed:** [PR #536](https://github.com/agslima/file-server-management/pull/536), head `5aef2fcb47a19d3827f278ec3a8267237a29c794`, tested merge `bdaedcf0830d58a349f9e7d575d2664557cc5354`, [CI run 52444763787](https://github.com/agslima/file-server-management/actions/runs/52444763787). Go checks (job 162236329696), coverage, lint, document drift, ledger, security ownership, pre-E2E, all three E2E jobs and [aggregate gate](https://github.com/agslima/file-server-management/actions/runs/52444763787/job/162239165743) succeeded. Backend, frontend, verification-policy and model jobs skipped as inapplicable. All eight required contexts on the head matched the active manifest's integration IDs and succeeded. The [planner job](https://github.com/agslima/file-server-management/actions/runs/52444763787/job/162236238074) succeeded; artifact 18112977362 recommended R3/L4 across six domains and flagged unknown paths for triage. This report is advisory, not evidence of execution. [PR #548](https://github.com/agslima/file-server-management/pull/548), [CI 52906991225](https://github.com/agslima/file-server-management/actions/runs/52906991225), tested merge `176350a8771c4fcaf64c4709bc52f86ceeb784b8`, also passed Go, policy validation, E2E and aggregate gate.

**Additional acceptance controls and discrepancies:**

- [PR #546](https://github.com/agslima/file-server-management/pull/546), [CI 52675953802](https://github.com/agslima/file-server-management/actions/runs/52675953802), tested merge `3c7940d1efc3cf8b18e9886421911d88009b8913`: policy validation (163018275793), model and aggregate gate (163019804469) succeeded; application/E2E checks skipped. This is a model/policy change, not the pure documentation scenario. Planner artifact 18210215648 recommended R2/L3 for INV-LIFECYCLE/MUTATION; PR assessment was R3/L4. Accept the higher semantic risk for this review, not the automated recommendation. No automatic effective-risk enforcement is claimed.
- Negative propagation: [PR #511, CI 51733400654](https://github.com/agslima/file-server-management/actions/runs/51733400654), head `c953532fda99a184a7447abc57c5a73cf35e3e1e`, tested merge `d2dc9637086b1146b3e7d1ff13bba8f86a5362a6`: compatibility check failed with no merge base (exit 128), pre-E2E and aggregate gate failed, E2E skipped. PR merge preceded completion of this failed run; this demonstrates failure propagation, not that the historical merge was prevented or that a bypass occurred. Separately investigate historical merge timing and checkout ancestry; do not waive or suppress the failed check.
- Active ruleset 11270237 was re-read on 2026-12-31 and matched all eight manifest contexts and integration IDs. No workflow, ruleset, required-check, threshold or capability-status change was made in this reconciliation.
- Repeated hosted [Auth](evidence/mutation_pilot_report_internal_auth.md) and [AuthZ](evidence/mutation_pilot_report_internal_authz.md) artifacts and [model controls](verification/upload-scan-gate-conformance.md) have been inspected. The uncovered AuthZ mutant remains explicitly classified; model evidence remains bounded. Stage 7E is already implemented (CL-089; see below).

Both controlled scenarios now have recorded results. Selective enforcement is demonstrated for the reviewed revisions; closure is conditional on the evidence record satisfying mandatory checks and being merged. Historical merge timing, advisory risk recommendation and uncovered mutant follow-up are explicitly tracked limitations, not reasons to silently change enforcement.

**Exit criterion:** Selective enforcement is justified and operationally documented, the active ruleset matches the repository manifest, and post-merge path-selection behavior is demonstrated with the two controlled PR scenarios.

**Stage 6 exit criteria:**

1. Existing and newly adopted verification activities are mapped to risk profiles, invariant domains, and relevant Capability Ledger claims.
2. Selected automation produces reproducible evidence tied to the tested commit.
3. Behavioral and adversarial evidence covers the critical paths selected for the current baseline; known gaps are explicitly tracked.
4. At least one formal-model pilot has either produced a reviewed model-to-implementation conformance argument or resulted in a documented, evidence-based decision to defer formalization.
5. CI enforcement is limited to checks whose reliability and maintenance costs are understood and whose scope is justified.
6. No planner recommendation is mistaken for an executed check, no model proof is mistaken for implementation proof, and no policy document is mistaken for implemented capability.

### Stage 7B — Risk-to-evidence enforcement (report-only observation)

**Status:** 🟡 Introducing the advisory first increment; hosted and trusted-base representative observations remain pending.

Approved scope: effective risk is max(planner, reviewed); machine-readable evidence requirements for selected R3/L4 changes; a revision-bound assurance record links claim, argument, assumptions, limitations, actual outcomes and acceptance, with ledger IDs and invariant triage. Distinguish pass, fail, inconclusive and justified N/A. The trusted-base planner remains advisory. Observe actual CI job results without introducing another required status context, a blanket campaign requirement, automatic capability promotion or independent-review claim.

[Stage 7B policy and observation protocol](verification/risk-to-evidence.md) and CL-092 describe the bounded pilot. A successful report job does not imply completeness or merge authorization; the existing required checks remain unchanged. Only after representative complete/incomplete/escalated/lower-risk PRs and documented evidence review may a separate selective enforcement decision be proposed.

### Stage 7E — PHP and cross-service assurance

Approved scope: PHP coverage with OtterWise, authorization-negative tests, shared Go/PHP vectors and caller-bound cross-tenant acceptance. Implementation and hosted evidence are tracked in CL-089 and [behavioral acceptance](verification/behavioral-acceptance.md#stage-7e--caller-bound-cross-tenant-acceptance). The existing merge-gate contexts are retained; PHP coverage is advisory. No production authentication policy is changed. PHP mutation testing remains conditional on a meaningful scope and observed coverage baseline; see [evidence operations](verification/evidence-operations.md).

**Observed implementation and hosted evidence:** [PR #547](https://github.com/agslima/file-server-management/pull/547) merged; [CI 52759515340](https://github.com/agslima/file-server-management/actions/runs/52759515340), tested merge `a9949a681789c8ef06fdd62f50f226f123353172`: PHP smoke (28 tests, 105 assertions), Go denial vectors, disposable cross-tenant acceptance and aggregate gate passed. Backend Coverage generated and validated Clover (162/213 lines, 76.05%) and uploaded to OtterWise. The workflow does not retain Clover as a GitHub artifact; OtterWise processing/path mapping is not independently verified. See [acceptance evidence](verification/behavioral-acceptance.md#stage-7e--caller-bound-cross-tenant-acceptance). CL-089 remains partial pending separate claim promotion; PHP mutation testing remains conditional. Do not repeat the implemented Stage 7E scope.

### Future stages — not yet scoped

The following areas remain within the broader blueprint objective but have not been designed as committed stages. They are placeholders for later planning, not approved implementation commitments.

| Future area | Possible direction | Status |
| :-- | :-- | :-- |
| Broader cross-language behavioral conformance | Expansion beyond the Stage 7E bounded create-folder denial contract into other API, authorization, task, and error semantics. | Not yet scoped |
| Advanced program analysis | Evaluate targeted dynamic analysis, symbolic execution, SMT-backed checks, and additional static-analysis rules for specific high-risk boundaries. | Not yet scoped |
| Formal assurance expansion | Decide whether further Lean proofs, model checking, refinement relations, or proof-carrying specifications provide sufficient incremental value. | Not yet scoped |
| Adversarial campaign operations | Define recurring red-team campaigns, test-case curation, corpus management, regression promotion, and ownership. | Not yet scoped |
| AI-agent assurance evaluation | Evaluate agent-generated change quality, instruction adherence, evidence accuracy, reviewer effectiveness, and regression rates using controlled tasks. | Not yet scoped |
| Verification evidence operations | Consider durable evidence retention, trend reporting, periodic assurance reviews, and ownership/SLOs for verification infrastructure. | Not yet scoped |

### Open decisions and roadmap maintenance

The following items must be resolved as the corresponding work is planned; they do not invalidate the documentation baseline:

1. **Planner mapping governance:** Define how new repository areas are detected and how false-positive/false-negative classifications are periodically reviewed; the existing PR #477 regression tests protect known workflow-trigger relationships but do not eliminate semantic mapping drift.
2. **Behavioral acceptance expansion:** The upload-lifecycle pilot is complete; the Stage 7E bounded caller-bound folder slice has hosted evidence, while a general multi-tenant authorization matrix remains outside scope.
3. **Formal assurance expansion:** The upload scan-gate pilot is complete. Future candidates must resolve their own semantics first, including queued-work authorization consistency (`INV-AUTHZ`), filesystem symlink/TOCTOU and adapter-specific confinement (`INV-PATH`), content-to-verdict binding and adapter publication semantics (`INV-LIFECYCLE`/`INV-MUTATION`), and audit durability/failure behavior (`INV-AUDIT`).
4. **Advisory campaign observation:** Fuzzing, mutation, and model checking remain advisory. Define an observation period and evidence-based promotion criteria before making any of them required; no global coverage or mutation threshold is approved.
5. **Evidence ownership and retention:** Maintain accountable owners for planner mappings, periodic campaigns, and durable retention beyond the configured 30-day artifact windows.

Review this roadmap at each material stage transition and at least once per release. Update status only when the exit criteria have supporting repository evidence. Do not copy detailed claim status or test inventories here; link to the Capability Ledger and canonical verification documents instead.

---

## Milestone 0 — Baseline Integrity (1–2 weeks)

**Goal:** Lock down the smallest stable baseline and prevent doc/runtime drift.

**Status:** ✅ complete

**Completion criteria:**

1. CI gates baseline tests with no bypasses.
2. `docs/capability-ledger.md` includes runnable checks for all baseline claims.
3. Doc-drift check is green in CI.
4. README lists only baseline-validated capabilities; target-state is labeled.

---

## Milestone 1 — Read Path Baseline (2–4 weeks)

**Goal:** Deliver a minimal, validated read/list flow.

**Status:** ✅ complete

**Completion criteria:**

1. Implement gRPC read/list endpoint with File Engine final authz enforcement.
2. Integration test proves read/list behavior and authz rejection.
3. Docs updated in the same PR (`README.md`, `docs/api-reference.md`, ledger claim).
4. Demo evidence: CLI or gRPC transcript in PR description.

---

## Milestone 2 — Write Path Baseline (4–6 weeks)

**Goal:** Harden the async create-folder flow as a stable reference slice.

**Status:** ✅ complete

**Completion criteria:**

1. Async create-folder passes integration tests with task status persistence + audit events.
2. Basic performance guardrail (timeouts/retry behavior) documented.
3. Docs updated in the same PR; ledger claim updated if needed.
4. Demo evidence: integration test output excerpt.

---

## Milestone 3 — Upload Pipeline (6–10 weeks)

**Goal:** Introduce quarantine → scan → promote for uploads.

**Status:** ✅ complete

**Completion criteria:**

1. Integration test covers clean + quarantined paths.
2. Metrics/logs for scan duration and verdict emitted.
3. Docs updated in the same PR (`README.md`, `docs/api-reference.md`, threat model notes).
4. Demo evidence: scripted scenario output.

---

## Milestone 4 — Observability & Audit Sink (10–12 weeks)

**Goal:** Close the loop on operational visibility and audit durability.

**Status:** ✅ complete

**Completion criteria:**

1. OTEL export wired for API + worker (basic traces).
2. External audit sink integration with minimal validation.
3. Docs and ledger updated in the same PR.
4. Demo evidence: trace + sink output excerpt.

---

## Milestone 5 — Governance Hardening (12–16 weeks)

**Goal:** Prevent regressions and reduce operational risk.

**Status:** ✅ complete

**Completion criteria:**

1. Doc ownership metadata added to key docs.
2. Quarterly alignment review cadence documented.
3. Architecture conformance checks in CI (proto sync, endpoint inventory).

---

## Milestone 6 — Target-State Hardening Promotions (16–24 weeks)

**Goal:** Convert currently documented target-state controls into baseline-validated capabilities.

**Status:** ✅ complete

**Completion evidence:**

1. Enterprise identity integration promotion completed (`CL-042`) with deterministic, CI-gated OIDC validation.
2. Upload operational hardening baseline completed (`CL-043`).
3. Observability/alertability hardening baseline completed (`CL-044`).
4. Storage parity hardening baseline completed (`CL-045`).
5. Governance controls baseline completed (`CL-046`).

**Completion criteria:**

1. Enterprise identity integration (`CL-042`) is baseline-validated and CI-gated.
2. Hardening controls for upload/observability/storage/governance are promoted with claim IDs and runnable validations.
3. Remaining production rollout tasks are tracked in the next milestone.

---

## Milestone 7 — Production Operations Closure (24–32 weeks)

**Goal:** Close remaining production-grade gaps after baseline promotion work.

**Status:** ✅ complete

**Current progress:**

1. Upload API contract promotion is baseline-validated (`CL-047`).
2. OTEL production deployment hardening checks/drills are baseline-validated (`CL-048`).
3. Governance next-step control-plane baseline is validated (`CL-049`).

**Completion criteria:**

1. Real paging-provider delivery is validated in production-like drills (beyond simulated/exporter-down drills) with deterministic verification output.
2. Upload/scanner operational alerting and runbook ownership are finalized (SLO thresholds, on-call ownership, escalation mapping).
3. `docs/capability-ledger.md`, `README.md`, and `docs/roadmap-ledger-gap-analysis.md` remain synchronized whenever production rollout controls are promoted.

---

## Milestone 8 — Sustainability & Ownership Resilience (32–40 weeks)

**Goal:** Reduce operational concentration risk and stabilize long-horizon governance.

**Status:** ✅ complete

**Completion criteria:**

1. Branch-protection mapping is documented (always-required checks vs path-scoped checks) and referenced from governance docs.
2. Named backup maintainers are assigned for each core capability domain (security/platform/backend/data-plane) and reflected in ownership docs.
3. Sustainability metrics are tracked at release cadence and exported as markdown artifact for PR/release notes.
4. Quarterly alignment checklist generation is automated via script-backed issue body generation.
5. Bus-factor drill path is scripted: baseline checks, production hardening drill, secrets rotation drill, and DLQ restore drill.

---

## Milestone 9 — Productization & Operations Expansion (40–52 weeks)

**Goal:** Expand mutation/governance/operability surface and reduce maintenance cost with claim-backed controls.

**Status:** ✅ complete

**Completion evidence:**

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

**Completion evidence:**

Deployment realism controls are baseline-validated (`CL-070`). Human-resilience
ownership metadata is documented, but independent reviewer continuity is not
implemented and remains deferred until the first independent contributor joins
(`CL-069`).

---

## Milestone 11 — Performance Budgets & Capacity Planning (64–68 weeks)

**Goal:** Enforce latency/error budgets and reproducible hot-path profiling.

**Status:** ✅ complete

**Completion evidence:**

Both checks align to capability-ledger `CL-071` evidence with runnable validation commands and PASS status.

1. k6 smoke/soak budget enforcement and investigation policy are baseline-validated (`CL-071`).
2. Hot-path pprof capture workflow is script-reproducible (`CL-071`).

---

## Milestone 12 — Continuous Security Posture Hardening (68–72 weeks)

**Goal:** Keep security posture continuously reviewable with deterministic checks and drills.

**Status:** ✅ complete

**Completion evidence:**

Both controls map to capability-ledger `CL-072` with runnable validation commands and PASS status.

1. Threat-model diff prompt automation and focused negative regression suite are baseline-validated (`CL-072`).
2. Supply-chain checks and secret-rotation continuity drill expansion are baseline-validated (`CL-072`).

---

## Milestone 13 — Product UX End-to-End Demo Flows (72–74 weeks)

**Goal:** Demonstrate product and operator flows end-to-end in a runnable thin client.

**Status:** ✅ complete

**Completion evidence:**

1. Frontend thin-client demo covers product UX (login, tenant, folder, upload, mutations) and operator UX (DLQ/retry, cleanup, effective policy, drift, evidence pointers) (`CL-009`).
2. Deterministic `scripts/e2e/demo_5_minute.sh --mode=mock` narrative is available for repeatable demos (`CL-009`).

---

## Milestone 14 — Cognitive-Load Reduction (Boundaries + Generated Docs + Onboarding) (74–78 weeks)

**Goal:** Keep contributor velocity high through enforceable boundaries, generated docs, and one-command onboarding/demo.

**Status:** ✅ complete

**Completion evidence:**

1. Architecture conformance boundary enforcement is expanded and validated in guardrail scripts (`CL-073`).
2. Generated docs include endpoint inventory, SDK examples inventory, and governance policy schema docs (`CL-073`).
3. One-command onboarding + demo (`make bootstrap && make demo`) produces deterministic output and evidence links (`CL-073`).

---

## Milestone 15 — Durable mutation coordination

**Proposed for a separate branch and PR.** Prevent API replicas and workers from publishing obsolete object versions after competing mutations, restarts or delayed retries. Preserve pending scans so operators can recover quarantined uploads after API replacement without asking clients to upload the bytes again.

### What the local fix covers

The original restore flow read quarantine metadata, scanned the staged file and wrote the old metadata back after promotion. A delete or replacement during scanning could make that clean verdict stale. Checking only the quarantine status would miss a replacement that was also quarantined.

Within one [UploadService](../file-engine/internal/services/upload_service.go), uploads, restores, scan retries, moves and deletes now reserve affected paths during commit. Restore scans outside the reservation, then checks that the current entry still exists, is quarantined and matches the scanned staging path and checksum. A mismatch records a `metadata_changed` denial before publication. After a successful move, restore updates the latest metadata to preserve lifecycle changes. Scan retries also reject obsolete entries.

The [regression tests](../file-engine/internal/services/upload_service_test.go) reproduce deletion and replacement during a scan, check that deletion waits during promotion, and verify that a scan timeout preserves quarantine and a retry entry. Run them from the repository root.

```bash
cd file-engine
go test -race ./internal/services -run 'TestRestoreRejectsStaleScan|TestDeleteWaitsForRestoreCommit|TestUploadScannerTimeoutPreservesQuarantine' -count=30
```

### Remaining failure modes

Each service instance owns its own metadata and reservations. If process A pauses after checking a clean verdict, process B can delete or replace the same object in shared storage. A can then resume with stale authority. Deleting the destination as compensation could destroy B's replacement. A restart also loses in-memory ownership information.

An unreachable scanner can pass configuration validation and API readiness. If scanning fails, replacing the API loses the in-memory quarantine metadata and scan dead-letter queue (DLQ). The staged bytes may survive, but their filename omits the original destination directory. The replacement cannot list or retry the original entry and can reuse its numeric ID for another upload. Restoring scanner connectivity alone cannot recover that mapping. See [issue #509](https://github.com/agslima/file-server-management/issues/509) for the two-instance reproduction.

The [Capability Ledger](capability-ledger.md) limits the evidence for restore and duplicate delivery to the scenarios in `CL-055`, `CL-068` and `CL-076`. In particular, the in-process worker test does not establish deployed mutation-executor wiring or cross-worker exclusion. Scanner retry and cleanup (`CL-043`) and startup configuration (`CL-079`) do not establish recovery across API replacement.

### Proposed design for the next PR

1. **Start with quarantine restore versus delete and replacement.** Introduce a File Engine metadata repository backed by PostgreSQL. Persist tenant, normalized path, immutable object version, staged content identity, scan verdict, operation ID and state. Define how to migrate existing objects and reject unverifiable versions.
2. **Claim each mutation in a short transaction.** Check the expected version and state, persist the idempotency result or pending operation, and issue a monotonically increasing ownership token. Reserve both paths for a move in a consistent order. Keep scanning and storage I/O outside database transactions.
3. **Enforce ownership at publication.** Bind the clean verdict to the exact staged version. Require storage preconditions that reject stale writers, or write immutable versions and publish through a conditional metadata pointer that all readers honor. Preserve deletion generations so a delayed restore cannot recreate a deleted path. Fail closed where an adapter cannot enforce the guarantee.
4. **Recover interrupted operations.** A database transaction cannot atomically commit an external storage write. Reconcile pending operations against the recorded version and storage state after a crash. Report success only after verifying the commit. Never remove a newer version during recovery.
5. **Persist pending scans and retries.** Record the intended destination and staged version before scanning. On scanner failure, commit quarantine metadata and the DLQ entry together in PostgreSQL. Give each entry a globally unique, stable ID bound to the tenant, destination, staged path, version and checksum. Preserve attempts, last error and resolution state across replicas and restarts.
6. **Coordinate retry and cleanup.** Require a fresh clean scan of the recorded version and recheck ownership before promotion. Reject missing, unverifiable or superseded content. Protect pending and claimed versions from routine TTL cleanup. Record explicit expiry or cancellation decisions in the audit trail before removing staged bytes.

Keep Redis for task delivery and local reservations for efficiency. A Redis lease alone cannot stop an expired owner from resuming a write. Laravel continues to orchestrate requests. The File Engine performs final authorization and all storage mutations.

### Completion evidence

- Force a scanner connection failure, verify quarantine and capture the DLQ ID. Replace the API using the same database and storage, restore scanner connectivity and follow the [malware gate recovery procedure](runbooks/malware-gate-operations.md#recovery-steps). List and retry the original ID, verify exactly one publication at the original destination with the expected checksum, and confirm the entry stays resolved after another restart.
- Create a second failed upload after replacement and verify the old ID cannot act on it. Race retries against cleanup, deletion and replacement. Verify missing or altered bytes, scanner errors and non-clean verdicts never cause publication.
- Run two independent File Engine processes against shared metadata and storage. Pause one before publication, commit a competing delete or replacement, then resume it. Verify the stale write fails, the winning bytes and metadata agree, and the audit trail identifies both outcomes.
- Exercise concurrent restores, scan retries, moves, lifecycle cleanup, duplicate delivery, tenant isolation and restart recovery on both sides of the storage write. Verify unrelated paths can progress. Record evidence separately for each supported storage adapter.
- Apply [R3 / L4 verification](verification/risk-profiles.md). Review [tenant, authorization, path, lifecycle, mutation and audit invariants](verification/invariants.md). Extend the [scan-gate model and conformance analysis](verification/upload-scan-gate-conformance.md) to cover stale ownership and recovery, including a negative control.
- Add runnable multi-process validation and CI evidence to the ledger before promoting any distributed guarantee. Document migration, rollback and recovery procedures for operators.

---

## PR Policy (Applies to All Milestones)

1. Tests: include exact commands and output summary.
2. Demo evidence: transcript or screenshot in PR description.
3. Docs: README + relevant docs updated in same PR.
4. Capability ledger updated with claim ID + runnable validation.
