# Verification Evidence Operations

[//]: # (owner: Engineering Governance)
[//]: # (review_cadence: Per release)
[//]: # (last_reviewed: 2026-12-31)

This document defines operational ownership and evidence handling for the report-only verification planner and the bounded fuzz, mutation, formal-model and PHP coverage activities. It describes how to interpret existing automation; it does not make these activities required merge checks.

## Ownership

| Activity | Accountable role | Operational responsibility |
| :-- | :-- | :-- |
| Change mapping and planner tests | Engineering Governance | Maintain path rules, check catalog, deterministic planner behavior, and workflow-alignment regression tests. |
| Risk-to-evidence observation | Engineering Governance | Maintain the scoped assurance record, trusted-base classifier/validator, evidence disposition and observations; do not assert review independence or change gate enforcement through this report. |
| Backend Coverage and caller-bound contract fixtures | Backend and File Engine maintainers | Maintain PHP coverage scope, shared vectors, negative cases and positive controls; review OtterWise path mapping and upload outcomes. |
| Go fuzz campaigns and mutation campaigns for Auth, AuthZ and scanner | File Engine maintainers | Maintain target selection, seed corpus, tool versions, campaign bounds, and interpretation of findings. |
| Upload scan-gate TLA+ model | Security Architecture / File Engine maintainers | Maintain the model, positive/negative configurations, runner, and implementation-conformance limitations. |
| GitHub Actions workflows and artifacts | CI maintainers | Maintain least-privilege permissions, trigger conditions, job timeouts, artifact upload, and retention settings. |

These are role assignments, not claims of independent review. Where one maintainer performs multiple roles, the PR must disclose that limitation; automated review does not become independent human approval.

## Execution and evidence contract

| Activity | Trigger and scope | Timeout | Retention | Merge-gate status |
| :-- | :-- | :-- | :-- | :-- |
| Verification planner | Every PR to main; computes a report from the PR base/head diff and runs planner/API-adapter tests | 5 minutes | JSON/Markdown artifact: 30 days | Advisory; excluded from PR Merge Gate dependencies |
| Risk-to-Evidence Report | Every PR to main after aggregate and selected CI jobs; current PR metadata and trusted-base plan/validator, candidate bootstrap explicitly identified | 5 minutes | JSON/Markdown report and plan: 30 days | Advisory; excluded from PR Merge Gate dependencies; a green report job does not mean completeness passed |
| Backend Coverage | Backend-path PRs and pushes to main; PCOV/Clover for app/ via tests/Unit; OtterWise only on main pushes or same-repository non-bot PRs | 10 minutes | Clover XML generated and validated in job; not uploaded as a GitHub artifact | Advisory; excluded from PR Merge Gate dependencies; the existing unit smoke gate remains required |
| Go fuzz campaign | Weekly Monday 03:40 UTC and manual dispatch; three selected targets, 60 seconds each | 15 minutes | Logs artifact: 30 days | Advisory; not a required PR check |
| Auth, AuthZ and scanner mutation pilots | PR changes to Auth, AuthZ or scanner adapter paths, the PostgreSQL authorization test or helper, migrations 0001/0002, Go module files, workflow, shared action or any of the three pilot Markdown reports. Manual dispatch runs all three packages and scanner claims. | 15 minutes per Auth/AuthZ attempt, 20 minutes per scanner attempt and scanner claims job; 10-minute cap on Gremlins | Three attempts per package, scanner claim/fault-control artifact, 30 days per artifact | Advisory without score thresholds |
| Upload scan-gate model | PRs changing the model runner, model files, conformance document, or relevant workflow; separate weekly Monday 04:00 UTC and manual dispatch | 5 minutes | Model log artifact: 30 days | Advisory; not a required PR check |

The PR model job is path-scoped in .github/workflows/ci.yml. The scheduled/manual model workflow is .github/workflows/upload-scan-gate-model.yml. The planner maps model paths to the upload-scan-gate-model activity, but its report remains a recommendation and is not an execution record.

## Failure interpretation and reruns

- **Planner:** a successful planner job means policy validation, tests, and report generation completed for that run. Inspect the JSON/Markdown artifact and the actual workflow jobs separately; planner recommendations do not prove those jobs ran. If the planner job fails, treat its report as unavailable. Rerun only for a credible transient runner/service failure; fix policy, test, or parsing failures rather than repeatedly retrying them.
- **Risk-to-evidence:** inspect the report disposition separately from job success; missing, stale, malformed or cancelled evidence is inconclusive. A failed observed aggregate gate cannot be overridden. Update the PR assurance record and rerun this advisory job only if the same head/base are current. See [Stage 7B](risk-to-evidence.md) for requirements and rollout.
- **Go fuzz:** a failed campaign is a finding or an inconclusive run until the log is inspected. Preserve and investigate any reproducer before rerunning. Retry only when evidence points to infrastructure/tooling failure; do not erase a reproducible crash by replacing it with a later green run.
- **Auth, AuthZ and scanner mutation:** inspect each package independently. Installation, prerequisite and mutation steps allow failures. A failed installation skips prerequisites and a failed prerequisite skips Gremlins. Each Auth job has a disposable PostgreSQL 16 service. Its prerequisite runs the PostgreSQL auth and integration tests and rejects missing required cases or skips. AuthZ runs its unit suite without PostgreSQL. The planner retains the `authz-mutation-pilot` identifier for the existing Auth/AuthZ jobs; scanner evidence is reported separately. All packages build Gremlins from the immutable upstream v0.8.0 source commit, check the tracked Go module and checksum file identities, verify dependencies and build in readonly module mode. Scanner prerequisites include the exact wire-frame/progress tests, race, coverage and vet; the separate advisory claim/fault-control job retains CL-079/080 validation and isolated overlay results. No scanner score threshold or capability promotion is introduced.
  - Set the Actions repository secret `MUTATION_POSTGRES_PASSWORD` to a unique password used only by the disposable service. Auth passes it separately from the connection URL via `PGPASSWORD`. A missing secret prevents database startup. Fork and Dependabot PRs run AuthZ and scanner without the database secret. For complete evidence, dispatch the workflow on a trusted revision with the secret configured.
  - For each full run, inspect three artifacts per package named `{package}-mutation-pilot-{run_id}-run-{run_attempt}-attempt-{attempt}`. A partial rerun produces evidence only for rerun jobs. Inspect `environment.txt`, `install-outcome.txt`, `prerequisite-outcome.txt`, `mutation-outcome.txt`, prerequisite output, `mutation-report.json` and `mutation-run.log`. The shared action attempts evidence upload even when earlier steps fail.
  - A missing artifact, unsuccessful step, missing or invalid report, failed baseline, timeout, skipped or errored mutant makes that campaign **inconclusive**. Service startup failure or job cancellation may prevent evidence collection. Count individual mutation records because the Gremlins total can omit timeouts. Review survivors, uncovered and non-viable cases separately. A green workflow alone does not establish test effectiveness. Inspect the separate `scanner-claims-{run_id}-run-{run_attempt}` artifact for the tested revision, CL-079/CL-080 test logs and fault-control results.
- **Upload scan-gate model:** success requires the positive model check to complete and all seven fault controls to produce the expected NoUnsafePublication counterexamples and all four reachability witnesses to produce their expected violations. A TLC error, missing expected counterexample, timeout, or absent log is a failed/inconclusive model run. Inspect the model log and correct model/tool/runner failures before treating a later run as evidence.

- **Backend Coverage:** inspect coverage generation, XML validation and OtterWise upload separately; GitHub XML retention is not implemented. The report must contain application files and nonzero executable/covered statements. A failed coverage job is not successful evidence even though it is advisory. Fork and bot PRs generate/validate the report without receiving the OtterWise token; no retained GitHub XML artifact is guaranteed. The uploader uses the same repository secret as Go, a separate component (backend), the workspace base directory for Clover's absolute paths, and pinned action/uploader revisions. Run 52759515340 validated Clover and reported successful OtterWise upload (162/213 lines, 76.05%); verify processing and file paths appear as backend/app/... in the OtterWise UI separately. Missing token or upload errors fail the advisory job. PCOV measures line coverage, not branch/path coverage. No percentage threshold is enforced.
- **Stage 7E mutation decision:** no Infection dependency or mutation score gate until PHP owns meaningful independently testable domain/policy logic or a scoped header-forwarding mutation pilot is justified by a reproducible coverage baseline. Present a pinned version compatible with locked PHPUnit, a selected production-code scope and surviving/uncovered mutant handling before adoption. Offline harness controls are not PHP mutation testing.

For any activity, use GitHub's failed-job rerun only when the failure is plausibly transient. A rerun is a new execution attempt, not a deletion of the original failure; retain the original run/artifact reference in the PR or investigation record when it informs a decision.

## Evidence retention and records

- The planner, risk-to-evidence report, fuzz, mutation and model workflows explicitly retain their uploaded artifacts for **30 days**; this does not include PHP Clover XML. Evidence needed beyond 30 days must be copied to durable storage **before** it is linked from a PR, issue, release record, or investigation record; a link to the original workflow artifact alone is insufficient once the artifact expires.
- GitHub Actions run-log retention is controlled separately by repository settings. This policy does not assert a specific retention period for hosted run logs.
- Record the workflow run URL, job, commit/PR, result, and artifact name for material findings. For model evidence, include both positive and negative-control outcomes. For mutation evidence, include all three attempts for each package and their outcome files.
- A green aggregate merge gate does not imply that an advisory campaign ran, passed, or was reviewed.

## Change control

Changes to planner mappings, check catalog entries, workflow triggers, timeout bounds, failure semantics, or artifact retention must update this guide and the Capability Ledger in the same PR. Add or adjust planner regression tests whenever a path-to-check mapping or CI path trigger changes.
