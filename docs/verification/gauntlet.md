# The Gauntlet — Cumulative Verification Policy

[//]: # (owner: Engineering Governance)
[//]: # (review_cadence: Per release)
[//]: # (last_reviewed: 2026-12-11)

<p align="center">
  <img src="../assets/48297.webp" alt="the gauntlet" width="150"/>
  <br>
</p>

The Gauntlet is the repository's layered acceptance model. It asks for evidence proportional to risk and confidence required. It is not a single test command, a universal numeric score, or a claim that all four levels are currently automated.

## Cumulative levels

Each level includes the expectations of all lower levels. A change classified at L3 is expected to satisfy L1, L2, and L3; L4 includes all preceding levels plus its high-assurance obligations.

| Level | Purpose | Expected evidence |
| :-- | :-- | :-- |
| **L1 — Fast feedback** | Catch local defects quickly and consistently. | Formatting, lint/static checks, type/build checks where applicable, focused unit tests, generated-artifact cleanliness, basic QA sanity checks, and existing coverage/quality reports for touched packages where available. Coverage is diagnostic evidence, not a standalone quality guarantee. |
| **L2 — Behavioral acceptance** | Prove externally observable behavior and contracts. | Behavior-focused tests, Gherkin-style acceptance scenarios where useful, API/contract tests, integration/E2E tests, state-transition assertions, QA acceptance checks against user/operator expectations, and regression cases for the changed behavior. |
| **L3 — Adversarial assurance** | Challenge security and failure assumptions. | Negative tests, abuse cases, boundary and tenant-crossing tests, authorization-denial cases, malformed/untrusted input, replay/idempotency, concurrency/race/failure injection, focused security review, and targeted mutation testing where a suitable existing/approved tool is available. Mutation testing evaluates whether tests detect seeded faults; it is not a substitute for threat analysis or behavioral tests. |
| **L4 — High assurance / formal reasoning** | Establish confidence in a small set of critical invariants. | Explicit invariant statement, bounded formal model or proof where appropriate, assumptions and limitations, counterexample analysis, and separate evidence that the implementation conforms to the modeled behavior. |

The exact techniques are selected for the change. Static-analysis findings, complexity/duplication indicators, and coverage trends are interpreted in context; this policy introduces no global quality, coverage, or mutation-score threshold. For example, a documentation-only edit may need L1 link/drift checks, not artificial behavioral tests. A change to authorization or storage boundaries requires deeper evidence even if the diff is small.

## Acceptance and evidence rules

- **Relevant, not ceremonial:** run checks that exercise the changed behavior and its risk surface. Do not add unrelated tests merely to increase a count.
- **Observed, not inferred:** record actual command/workflow results. A test file existing, a CI workflow being configured, or a validation command appearing in the ledger is not execution evidence.
- **Failure is informative:** a failed, skipped-when-required, cancelled, or unavailable check is not a pass. Explain the disposition; do not silently waive it.
- **Negative behavior matters:** for security-sensitive changes, prove that prohibited actions are denied, not only that valid actions succeed.
- **Test the boundary:** verify the layer that owns the invariant. In this platform, the Go File Engine is the final authorization and filesystem-execution boundary; Laravel validation alone is not proof of that boundary.
- **Trace the evidence:** connect the PR/change to the affected Capability Ledger claim IDs, risk profile, Gauntlet level, invariant references (if any), and actual result.

## Evidence record

For each material verification activity, preserve enough information to reproduce and audit the result:

- repository and commit/PR identity;
- affected claim IDs and invariant IDs, where applicable;
- assigned risk profile and required Gauntlet level;
- exact command or workflow/job/check name;
- result (pass/fail/skipped/not run) and relevant output or artifact pointer;
- environment/fixture assumptions and execution date.

Evidence may be recorded in the PR description, CI run, test report, or a durable artifact referenced by the Capability Ledger. Do not copy large logs into the ledger.

## Promotion discipline

A capability may be described as implemented only when the corresponding implementation-level evidence supports the claim. For L3/L4 work, successful happy-path tests are insufficient without the required adversarial or invariant-focused evidence. A formal model is supporting evidence for the model; it does not by itself establish implementation correctness.

This policy does not introduce a global coverage percentage, mutation score, or pass-count threshold. No new mutation-testing, QA, static-analysis, or formal-methods tooling is added here. Tool adoption and enforceable thresholds require a demonstrated baseline, maintenance-cost assessment, and risk-based rationale before adoption.
