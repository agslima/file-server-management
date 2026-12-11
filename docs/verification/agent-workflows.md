# Multi-Agent Verification Workflows

[//]: # (owner: Engineering Governance)
[//]: # (review_cadence: Per release)
[//]: # (last_reviewed: 2026-12-11)

This document defines a practical workflow for using one or more AI agents and human contributors to implement, challenge, and verify repository changes. It establishes role boundaries, handoffs, evidence expectations, and disagreement handling. It does not require a particular vendor, model, orchestration framework, or number of agents.

Read this document together with [Adversarial Review & Change Verification](adversarial-review.md), the [Risk Profiles](risk-profiles.md), and [The Gauntlet](gauntlet.md). The Capability Ledger remains the only source of truth for capability status and claim-to-evidence traceability.

## 1. Goals and non-goals

The workflow aims to:

- reduce confirmation bias and implementation blind spots;
- separate implementation, adversarial discovery, and verification responsibilities where practical;
- make handoffs reproducible and evidence-oriented;
- ensure disagreements are resolved against code, tests, contracts, and explicit invariants;
- preserve human accountability for risk acceptance and merge decisions.

It does not assume that multiple agents are independent, that model agreement proves correctness, or that an agent can certify its own work. It does not introduce mandatory CI jobs, new tooling, or an approval gate that a single-maintainer repository cannot satisfy.

## 2. Roles and responsibilities

Roles describe responsibilities, not necessarily separate people, agents, or processes. One agent may perform more than one role for low-risk work, but role overlap must be disclosed. For higher-risk work, preserve separation as far as available resources allow.

| Role | Primary responsibility | Expected output |
| :-- | :-- | :-- |
| **Human change owner / maintainer** | Defines intent, scope, risk acceptance, and merge decision. Resolves unresolved trade-offs. | Approved scope, risk classification, acceptance decision, final handoff. |
| **Implementation agent** | Inspects the repository, implements the approved change, and runs relevant development checks. | Change summary, files changed, assumptions, commands/results, known limitations. |
| **Adversarial reviewer** | Independently challenges the diff against the stated objective, architecture, threat boundaries, and failure cases. Does not implement fixes in the same working tree. | Findings with severity, confidence, evidence/reproduction, and disposition recommendation. |
| **Verification agent** | Independently checks that the change and its claims are supported by executed validation and observable evidence. | Verification matrix with exact commands/checks, results, evidence references, and gaps. |
| **Documentation / traceability steward** | Checks affected docs, ADRs, and Capability Ledger references for consistency. Does not create a parallel capability or findings registry. | Documentation and traceability review, affected claim/invariant references, unresolved drift. |

A human maintainer may perform the change-owner role while using AI agents for the other roles. If the maintainer also implements or verifies the change, that overlap must be stated rather than hidden.

## 3. Select workflow depth by risk

Use the highest applicable risk profile and its minimum Gauntlet level. Do not use agent count as a proxy for assurance.

| Risk profile | Practical workflow |
| :-- | :-- |
| **R0 — Routine** | Implementer performs the change and relevant checks; a proportionate self-review or lightweight second-pass review checks scope, links, and regressions. |
| **R1 — Bounded** | Separate adversarial review and verification passes are preferred. One agent may perform both only when availability is limited; disclose the overlap. |
| **R2 — High** | Use distinct implementation, adversarial-review, and verification passes where possible. Add specialist review objectives for the affected security, resilience, API, or supply-chain surface. Human maintainer explicitly reviews findings and evidence. |
| **R3 — Critical** | Require a deliberate assurance argument against the affected invariant, adversarial evidence, explicit assumptions/limitations, and implementation-conformance evidence. Use distinct review and verification passes where feasible. If independent qualified human review is unavailable, disclose that limitation and do not represent AI review as a substitute. |

The workflow does not lower the required Gauntlet level. If a role or technique is unavailable, record the gap and its rationale; do not silently treat unavailable work as completed.

## 4. Standard change workflow

### Step 1 — Human scope and risk definition

Before implementation, the change owner defines:

- desired outcome and explicit non-goals;
- affected components, contracts, and trust boundaries;
- relevant Capability Ledger claim IDs and invariant IDs, where known;
- risk profile and minimum Gauntlet level;
- acceptance criteria and required evidence;
- constraints on files, dependencies, generated artifacts, and architecture.

For material changes, capture this in the issue or PR description. If scope or affected trust boundaries change, reassess the risk profile before proceeding.

### Step 2 — Repository reconnaissance and implementation

The implementation agent reads the applicable root and scoped `AGENTS.md` files, the relevant ledger claims, architecture decisions, and existing tests before editing.

The agent implements only the approved scope, avoids unrelated changes, and runs relevant checks. Its handoff must distinguish:

- what changed and why;
- what did not change;
- assumptions and design choices;
- exact commands/checks executed and observed results;
- checks not run, failures, and known limitations;
- affected claims and invariants.

A test or command being present in the repository is not evidence that it was executed.

### Step 3 — Adversarial review

The adversarial reviewer receives the final diff, stated objective, acceptance criteria, risk profile, and relevant repository policies. Where practical, provide the objective and diff before the implementation agent's rationale so the reviewer can challenge the design without inheriting its framing. Supply additional context when omitting it would make the review misleading.

The reviewer should:

1. Reconstruct the changed behavior from the diff and relevant surrounding code.
2. Identify trust boundaries, privileged operations, and invariants touched.
3. Look for prohibited outcomes, negative paths, boundary cases, concurrency, replay, and failure recovery as applicable.
4. Challenge whether tests would detect realistic defects, not merely whether tests were added.
5. Report findings with severity, confidence, affected location/behavior, preconditions, impact, and evidence or reproduction steps.
6. State inspected areas, uninspected areas, tools actually used, and remaining uncertainty.

The reviewer must not silently modify the implementation or its working tree. Investigation changes, if needed, belong in an isolated worktree or separate branch and must be identified as such.

### Step 4 — Finding triage and remediation

The change owner and implementation agent evaluate each finding against source, contracts, reproduction evidence, and intended behavior.

For each material finding:

- confirm, reject, or request additional evidence;
- preserve severity and confidence as separate assessments;
- record the disposition and rationale;
- implement accepted fixes in the change branch;
- identify any deferred risk, owner, and follow-up where appropriate.

Do not reject a finding merely because it is inconvenient or because another agent disagrees. Do not accept a speculative finding as a confirmed defect without evidence. If a disagreement cannot be resolved, record it and let the human change owner decide whether to pause, narrow scope, seek expertise, or accept a documented residual risk.

After remediation, the adversarial reviewer should inspect the remediation and nearby effects. A fix can introduce a new defect; closing a finding is not merely changing its status.

### Step 5 — Verification

The verification agent starts from the updated diff and the declared acceptance criteria. It should not rely solely on the implementation agent's report.

It checks, as applicable:

- the exact required Gauntlet activities for the risk profile;
- relevant build, unit, behavioral, integration, and end-to-end checks;
- lint, static analysis, formatting, and generated-artifact cleanliness;
- negative/security/failure-path tests and specialist evidence;
- claim-specific Capability Ledger validations;
- whether reported outputs correspond to the current commit.

Record each check as **passed**, **failed**, **not run**, **blocked**, or **not applicable**, with a short reason and evidence pointer. Never convert a missing result into a pass. Re-run checks affected by remediation. The verification agent reports evidence and gaps; it does not unilaterally promote a ledger claim.

### Step 6 — Documentation and traceability

The documentation/traceability pass checks whether the change requires updates to:

- Capability Ledger claim descriptions, validation commands, or evidence references;
- ADRs or architecture documentation;
- threat-model analysis when assets, threats, trust boundaries, or controls materially change;
- API or operational documentation;
- scoped agent instructions when durable subsystem rules change.

Update the canonical source rather than duplicating its content elsewhere. A review finding does not create a new capability claim by itself. The Capability Ledger remains the only capability-status and claim-evidence registry.

### Step 7 — Human acceptance and merge

The human maintainer reviews the complete change, risk classification, findings and dispositions, verification evidence, documentation consistency, and residual risks.

The maintainer decides whether acceptance criteria are met, whether remaining risks are acceptable, and whether the change can be merged. Agent recommendations are inputs to this decision, not approval authority.

For material changes, the PR handoff should include the review and verification summaries described in the adversarial-review policy and Gauntlet evidence rules.

## 5. Model and agent diversity

Using different models or agent configurations for implementation and review can expose different assumptions and failure patterns. For example, one model may implement while another performs a fresh adversarial pass, and a third checks evidence.

However:

- Different model names, vendors, sessions, prompts, or accounts do not establish independence.
- Agents may share training data, common assumptions, similar blind spots, or the same incorrect premise.
- Agreement among several agents is not proof; disagreement is not automatically evidence that one is right.
- Re-running the same prompt against the same context is not a meaningful independent review.
- A reviewer should inspect the actual diff and evidence, not merely critique a summary written by the implementer.
- Do not ask a reviewer to confirm that the implementation is correct. Ask it to find ways the change could violate its stated properties.

A useful rotation pattern is implementation by one agent followed by review from a different model or a fresh context, then evidence verification from a separate pass. Treat this as diversity of perspective, not independent human approval or formal assurance.

## 6. Context isolation and information handoff

A fresh review context can reduce anchoring, but withholding essential facts can also produce misleading findings. Share the minimum context needed to understand the objective and evaluate the diff.

A useful reviewer packet contains:

1. PR/commit identity and complete diff.
2. Objective, acceptance criteria, and explicit non-goals.
3. Risk profile, Gauntlet level, affected components, and trust boundaries.
4. Relevant root/scoped instructions and canonical policy links.
5. Relevant Capability Ledger claim IDs and invariant references.
6. Commands and checks already executed, with actual results.
7. Known constraints or external assumptions that materially affect interpretation.

Do not include secrets, credentials, personal data, or unnecessary production data in agent context. Use sanitized fixtures and least-privilege tool access. Agents should not be given authority to merge, alter branch protection, change secrets, or bypass repository controls merely to complete a review.

## 7. Handling disagreement and conflicting recommendations

Resolve disagreements through evidence and explicit decision ownership:

1. Restate the disputed claim precisely.
2. Identify whether it concerns a fact, interpretation, risk tolerance, or design preference.
3. Ask each reviewer for code locations, preconditions, evidence, and falsifiable reasoning.
4. Reproduce the behavior or run a targeted test when practical.
5. Consult the canonical architecture decision, threat model, invariant, or contract.
6. Record the outcome, rationale, and any unresolved uncertainty.

The human maintainer owns risk acceptance and final disposition. If a material security or data-integrity disagreement remains unresolved, do not treat model consensus as closure. Pause, narrow the change, seek qualified expertise, or document the unresolved risk explicitly before deciding whether to proceed.

## 8. Single-maintainer operation and independence

This repository may have only one available human maintainer. The workflow must remain usable without inventing an independent approver.

When no independent qualified human reviewer is available:

- The maintainer may implement and make the final decision, but should disclose that role overlap.
- Use an AI adversarial reviewer and a separate verification pass where practical.
- Record AI review and AI verification separately from human review.
- State explicitly that independent human review was unavailable.
- Do not count multiple AI agents, model rotation, or repeated sessions as independent human approval.
- The maintainer remains accountable for evaluating findings, evidence, and residual risk.

When another qualified contributor becomes available, use independent human review for changes where repository policy or risk warrants it. Any future branch-protection or approval enforcement must reflect actual contributor availability and be introduced as a separately reviewed governance change.

## 9. Reusable handoff template

Use or adapt this template in a PR description or review handoff. Do not create a separate persistent registry solely to store these summaries.

```markdown
### Change scope
- Objective:
- Non-goals:
- Risk profile / Gauntlet level:
- Components and trust boundaries:
- Capability Ledger claims / invariant IDs:

### Implementation
- Agent/person and role:
- Summary:
- Commands/checks executed and results:
- Checks not run or blocked:
- Assumptions and limitations:

### Adversarial review
- Reviewer and role:
- Review context/model (if AI-assisted):
- Scope inspected:
- Findings (severity / confidence / disposition):
- Uninspected areas and limitations:

### Verification
- Verifier and role:
- Check or evidence:
- Result (passed / failed / not run / blocked / not applicable):
- Evidence pointer:
- Revalidation after remediation:

### Human decision
- Maintainer:
- Independent human review: available / unavailable / not applicable
- Role overlap:
- Residual risks accepted or deferred:
- Decision and rationale:
```

## 10. Relationship to repository controls

This workflow describes how contributors and agents collaborate; it does not supersede:

- root and scoped `AGENTS.md` instructions;
- [Adversarial Review & Change Verification](adversarial-review.md), which defines review methodology and finding semantics;
- [Risk Profiles](risk-profiles.md) and [The Gauntlet](gauntlet.md), which define verification depth and evidence;
- the [Capability Ledger](../capability-ledger.md), which alone defines capability status and claim traceability;
- the [Threat Model](../threat-model.md), which defines the authoritative threat analysis;
- existing CI, branch protection, and repository permissions.

No new CI workflow, mandatory agent orchestration, vendor-specific integration, automatic merge permission, or independent-human-review gate is introduced by this document.
