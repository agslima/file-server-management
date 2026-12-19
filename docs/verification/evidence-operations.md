# Verification Evidence Operations

[//]: # (owner: Engineering Governance)
[//]: # (review_cadence: Per release)
[//]: # (last_reviewed: 2026-12-18)

This document defines operational ownership and evidence handling for the report-only verification planner and the bounded fuzz, mutation, and formal-model campaigns. It describes how to interpret existing automation; it does not make these activities required merge checks.

## Ownership

| Activity | Accountable role | Operational responsibility |
| :-- | :-- | :-- |
| Change mapping and planner tests | Engineering Governance | Maintain path rules, check catalog, deterministic planner behavior, and workflow-alignment regression tests. |
| Go fuzz and AuthZ mutation campaigns | File Engine maintainers | Maintain target selection, seed corpus, tool versions, campaign bounds, and interpretation of findings. |
| Upload scan-gate TLA+ model | Security Architecture / File Engine maintainers | Maintain the model, positive/negative configurations, runner, and implementation-conformance limitations. |
| GitHub Actions workflows and artifacts | CI maintainers | Maintain least-privilege permissions, trigger conditions, job timeouts, artifact upload, and retention settings. |

These are role assignments, not claims of independent review. Where one maintainer performs multiple roles, the PR must disclose that limitation; automated review does not become independent human approval.

## Execution and evidence contract

| Activity | Trigger and scope | Timeout | Retention | Merge-gate status |
| :-- | :-- | :-- | :-- | :-- |
| Verification planner | Every PR to main; computes a report from the PR base/head diff and runs planner/API-adapter tests | 5 minutes | JSON/Markdown artifact: 30 days | Advisory; excluded from PR Merge Gate dependencies |
| Go fuzz campaign | Weekly Monday 03:40 UTC and manual dispatch; three selected targets, 60 seconds each | 15 minutes | Logs artifact: 30 days | Advisory; not a required PR check |
| AuthZ mutation pilot | PRs changing file-engine/internal/authz/**, file-engine/go.mod, file-engine/go.sum, its workflow, or its evidence report; manual dispatch; three attempts | 15 minutes per attempt | Per-attempt artifact: 30 days | Advisory; no mutation threshold is enforced |
| Upload scan-gate model | PRs changing the model runner, model files, conformance document, or relevant workflow; separate weekly Monday 04:00 UTC and manual dispatch | 5 minutes | Model log artifact: 30 days | Advisory; not a required PR check |

The PR model job is path-scoped in .github/workflows/ci.yml. The scheduled/manual model workflow is .github/workflows/upload-scan-gate-model.yml. The planner maps model paths to the upload-scan-gate-model activity, but its report remains a recommendation and is not an execution record.

## Failure interpretation and reruns

- **Planner:** a successful planner job means policy validation, tests, and report generation completed for that run. Inspect the JSON/Markdown artifact and the actual workflow jobs separately; planner recommendations do not prove those jobs ran. If the planner job fails, treat its report as unavailable. Rerun only for a credible transient runner/service failure; fix policy, test, or parsing failures rather than repeatedly retrying them.
- **Go fuzz:** a failed campaign is a finding or an inconclusive run until the log is inspected. Preserve and investigate any reproducer before rerunning. Retry only when evidence points to infrastructure/tooling failure; do not erase a reproducible crash by replacing it with a later green run.
- **AuthZ mutation:** the install and mutation steps use continue-on-error. Consequently, a green overall job is not sufficient evidence that mutation analysis completed successfully. Inspect install-outcome.txt, mutation-outcome.txt, the JSON report, and run log for each attempt. A non-success install or mutation outcome, missing report, or incomplete run is **inconclusive**, not a clean mutation result. Investigate surviving, uncovered, timed-out, or errored mutants; do not infer a quality threshold from the pilot.
- **Upload scan-gate model:** success requires the positive model check to complete and the negative control to produce the expected NoUnsafePublication counterexample. A TLC error, missing expected counterexample, timeout, or absent log is a failed/inconclusive model run. Inspect the model log and correct model/tool/runner failures before treating a later run as evidence.

For any activity, use GitHub's failed-job rerun only when the failure is plausibly transient. A rerun is a new execution attempt, not a deletion of the original failure; retain the original run/artifact reference in the PR or investigation record when it informs a decision.

## Evidence retention and records

- The workflows explicitly retain their uploaded artifacts for **30 days**. Evidence needed beyond 30 days must be copied to durable storage **before** it is linked from a PR, issue, release record, or investigation record; a link to the original workflow artifact alone is insufficient once the artifact expires.
- GitHub Actions run-log retention is controlled separately by repository settings. This policy does not assert a specific retention period for hosted run logs.
- Record the workflow run URL, job, commit/PR, result, and artifact name for material findings. For model evidence, include both positive and negative-control outcomes. For mutation evidence, include all three attempts and their outcome files.
- A green aggregate merge gate does not imply that an advisory campaign ran, passed, or was reviewed.

## Change control

Changes to planner mappings, check catalog entries, workflow triggers, timeout bounds, failure semantics, or artifact retention must update this guide and the Capability Ledger in the same PR. Add or adjust planner regression tests whenever a path-to-check mapping or CI path trigger changes.
