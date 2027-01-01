# Branch Protection Mapping

[//]: # (owner: Project Maintainers)
[//]: # (review_cadence: Quarterly)
[//]: # (last_reviewed: 2026-12-18)

This document maps the active `main` ruleset to the workflows that produce
the required checks. The checked-in declarative snapshot is
`.github/rulesets/branch-rules.json`; the live GitHub ruleset must be kept
synchronized with it.

## Relationship to verification policy

The [Verification Strategy](verification/README.md) defines the broader risk-based verification and review process, including the [Gauntlet](verification/gauntlet.md), [risk profiles](verification/risk-profiles.md), [adversarial review](verification/adversarial-review.md), [critical domain invariants](verification/invariants.md), and [formal-methods policy](verification/formal-methods.md). The [Capability Ledger](capability-ledger.md) remains authoritative for capability claims and evidence; the [Threat Model](threat-model.md) remains authoritative for threat analysis.

This mapping describes only the checks enforced by the active branch ruleset. Passing required status checks does not, by itself, establish that every risk-selected verification activity was performed, that all domain invariants are implemented, or that a formal model matches production behavior. PR evidence and review remain governed by the canonical verification policy.

## Required status checks

The checked-in ruleset manifest requires exactly these eight contexts. The live ruleset remains subject to the post-merge synchronization procedure below; this document does not imply that the live server-side configuration has already been updated.

| Required context | Producer / enforcement | Policy |
| :-- | :-- | :-- |
| `PR Merge Gate` | `.github/workflows/ci.yml` → `PR Merge Gate` | Required aggregate of all applicable CI jobs, documentation governance, ledger baseline, and E2E results |
| `Validate PR Title` | `.github/workflows/ci-pr-validation.yaml` → `Validate PR Title` | Required semantic PR title |
| `Secret Scan (Gitleaks)` | `.github/workflows/ci-pr-security-scan.yaml` | Required on PRs; manual dispatch is non-blocking only |
| `Trivy Gate (Dependencies)` | `.github/workflows/ci-pr-security-scan.yaml` | Required HIGH/CRITICAL dependency scan |
| `Trivy Gate - Misconfig (IaC)` | `.github/workflows/ci-pr-security-scan.yaml` | Required HIGH/CRITICAL IaC scan |
| `CodeQL` | GitHub Advanced Security code-scanning status | Required code-scanning integration status |
| `Analyze (actions)` | `.github/workflows/codeql.yml` | Required CodeQL Actions-language analysis |
| `Analyze (go)` | `.github/workflows/codeql.yml` | Required CodeQL Go-language analysis |

The CodeQL workflow job contexts and GitHub Advanced Security's `CodeQL`
status are distinct checks. The ruleset also retains its CodeQL code-scanning
alert rule: security alerts at `high_or_higher` and code-quality alerts at
`errors`. These controls make CodeQL blocking under the current policy; it
must not be described as advisory.

## Aggregate gate: path-scoped CI checks

`PR Merge Gate` is the only required status context for jobs in
`.github/workflows/ci.yml`. It runs on every pull request and evaluates the
individual jobs according to their changed-path predicates.

| Changed scope | Expected jobs inside the aggregate |
| :-- | :-- |
| Every PR | Change Detection; Doc Drift Check; Pre-E2E Gate |
| Backend / PHP | Test Backend; Lint Backend; Ledger Baseline Gate; CL-020 Docker E2E; Upload Lifecycle E2E; OIDC Profile E2E |
| Frontend / UI | Test Frontend |
| File Engine / Go or shared create-folder denial fixture | File Engine Go Checks; File Engine Coverage (except bot PRs); Lint Go code; Ledger Baseline Gate; all three E2E jobs |
| Infrastructure | Lint Go code; Sustainability metrics; Ledger Baseline Gate; all three E2E jobs |
| Auth/AuthZ paths | Security ownership metadata reference check |
| Monitoring / observability | Platform ownership metadata reference check; Sustainability metrics |
| `docs/capability-ledger.md` | Ledger Baseline Gate |
| Verification planner/policy, merge-gate evaluator/tests, branch-rules manifest, or required-check producer workflows | Verification Policy Validation (conditional), evaluated by PR Merge Gate |
| Other documentation | Always-on Doc Drift Check and governance checks |

The aggregate fails if an applicable job is skipped, fails, is cancelled, or
returns any result other than success. The conditional Verification Policy
Validation job is also evaluated by the aggregate when planner/policy, gate,
ruleset, or required-check producer paths change. A path-scoped job may be skipped only
when its path does not apply. File Engine coverage is exempt from the
success requirement for bot-authored PRs because the workflow explicitly
excludes those runs. Backend Coverage is advisory and intentionally not an aggregate dependency. The existing CL-020 Docker E2E job includes its original VS-001 step and the separate caller-bound acceptance phase.

The aggregate evaluator lives at
`scripts/governance/pr-merge-gate.sh`. Any change to CI job IDs, path
predicates, or E2E conditions must update the evaluator and this mapping in
the same PR.


## Verification planning and policy validation

The `.github/workflows/ci.yml` runs `Verification Plan (report-only)` on pull requests. It publishes a deterministic change-to-risk/invariant plan and remains advisory; it is not a required status context and is not execution evidence.

A separate `Verification Policy Validation (conditional)` job runs only when planner/mapping policy, its tests, merge-gate evaluator, branch-rules manifest, governance documentation, or required-check producer workflows change. It validates JSON, planner/API-adapter and risk-to-evidence tests, the exact required-check manifest contract, and aggregate-gate tests. It is a dependency of `PR Merge Gate`, so failure blocks a policy-changing PR without adding a ninth required status context. For unrelated PRs it is skipped and the aggregate accepts that skip.

The `Risk-to-Evidence Report (advisory)` job runs downstream of the existing gate and is not a required context. See [Stage 7B](verification/risk-to-evidence.md); no planner, report, label or manual declaration bypasses or changes any required check.

## Documentation and ADR drift contract

The always-on `Doc Drift Check` validates the canonical documentation set:

- local Markdown links in the root guides, scoped `AGENTS.md` files, contributor/setup/governance docs, branch-protection mapping, Capability Ledger, and all ADRs;
- documented shell-script paths, resolved against the working directory shown in the command block;
- root/scoped `AGENTS.md` references and nearest-scope precedence;
- exactly one supported lifecycle status per ADR (`Proposed`, `Accepted`, `Superseded`, or `Deprecated`), with decision status kept distinct from implementation maturity;
- freshness of all five generated documentation artifacts (endpoint inventory, route maturity, dashboard references, SDK examples, and policy schema).

`scripts/governance/test-doc-drift-check.sh` exercises the checker against synthetic fixtures for broken links, missing scripts, invalid ADR status, and scoped-guide precedence drift. The PR job runs these self-tests before checking the repository itself.

## CodeQL and security policy

- PR security scans are always-on and blocking for pull requests.
- `workflow_dispatch` security scans may use `continue-on-error` for
  diagnostic/manual execution; that exception does not apply to PR runs.
- CodeQL runs on PRs, pushes to `main`, and scheduled cadence.
- Both language-analysis jobs, the GitHub Advanced Security CodeQL status,
  and the ruleset alert thresholds are required.

## Scheduled claim evidence (not PR status checks)

Workflow: `.github/workflows/promoted-claim-cadence.yml`.

- Weekly: CL-009, CL-070, CL-072.
- Manual/periodic: CL-071, CL-073.

These checks remain outside the required PR status list but must retain their
documented cadence/evidence paths in the Capability Ledger.

## Approval ownership model

Reference files:

- `.github/OWNERS` — current maintainer and future reviewer-readiness metadata.
- `.github/CODEOWNERS` — path ownership hints.
- `docs/ownership-backup-matrix.md` — single-maintainer limitation and
  independent-review activation plan.

The repository currently has one maintainer and no independent reviewer or
backup maintainer. CODEOWNERS does not provide independent approval when the
PR author is the sole owner. Reviewer-continuity enforcement remains deferred
until qualified independent reviewer coverage exists and its behavior has
been tested.

## Ruleset audit checklist

After merging a change to this policy:

1. Update the active `branch-rules` ruleset in GitHub Settings to match
   `.github/rulesets/branch-rules.json`.
2. Confirm the live required contexts exactly match the eight entries in
   **Required status checks** above. The last audit (2026-12-18) found 13 live
   contexts; the five redundant individual CI contexts must be removed.
3. Confirm the title context is exactly `Validate PR Title`, matching the
   configured workflow job name; `title-check` is stale documentation.
4. Confirm CodeQL's three distinct controls remain enabled: GHAS status,
   Actions matrix checks, and code-scanning alert thresholds.
5. Verify a docs-only PR passes through `PR Merge Gate` without requiring
   path-inapplicable code tests.
6. Verify a File Engine PR cannot pass if File Engine Go Checks, lint,
   applicable coverage, ledger baseline, or any applicable E2E job is skipped
   or fails.
7. Confirm the single-maintainer limitation remains accurately disclosed.
8. Update `last_reviewed` after the live ruleset has been verified.
