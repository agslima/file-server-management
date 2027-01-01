# Governance — Merge Gates & Workflow Policy

[//]: # (owner: Project Maintainers)
[//]: # (review_cadence: Quarterly)
[//]: # (last_reviewed: 2026-12-18)

This document defines the merge policy for `main`. The active GitHub ruleset
must require one stable aggregate CI result plus the independent PR title,
security, and CodeQL controls described below.

## Relationship to the verification architecture

Repository-wide verification policy is defined by the [Verification Strategy](verification/README.md), including its [risk profiles](verification/risk-profiles.md), [Gauntlet](verification/gauntlet.md), [adversarial-review policy](verification/adversarial-review.md), [critical domain invariants](verification/invariants.md), and [formal-methods policy](verification/formal-methods.md). The [Capability Ledger](capability-ledger.md) remains the only source of truth for capability status and claim-to-evidence traceability; the [Threat Model](threat-model.md) remains authoritative for threat analysis.

The merge checks below enforce the specific CI and repository controls listed in this document. They do not automatically prove every invariant, satisfy every risk-dependent verification activity, or establish that implementation conforms to a formal model. PRs must report the applicable evidence using the repository template; configured checks are not execution evidence for checks they do not run.

## Required merge checks

The declarative ruleset requires exactly these eight status contexts:

1. `PR Merge Gate`
2. `Validate PR Title`
3. `Secret Scan (Gitleaks)`
4. `Trivy Gate (Dependencies)`
5. `Trivy Gate - Misconfig (IaC)`
6. `CodeQL`
7. `Analyze (actions)`
8. `Analyze (go)`

The required status contexts are intentionally compact:

1. **`PR Merge Gate`** — aggregate result from `.github/workflows/ci.yml`.
   It verifies that always-on governance checks succeeded, every path-applicable
   test/lint/security-metadata/ledger job succeeded, and expected E2E jobs did
   not skip or fail.
2. **`Validate PR Title`** — semantic PR title validation from
   `.github/workflows/ci-pr-validation.yaml`.
3. **PR security scan checks** from
   `.github/workflows/ci-pr-security-scan.yaml`:
   - `Secret Scan (Gitleaks)`
   - `Trivy Gate (Dependencies)`
   - `Trivy Gate - Misconfig (IaC)`
4. **CodeQL controls**:
   - `CodeQL` — GitHub Advanced Security code-scanning status.
   - `Analyze (actions)` and `Analyze (go)` — workflow matrix checks from
     `.github/workflows/codeql.yml`.
   - The GitHub ruleset's CodeQL code-scanning rule remains enabled with the
     configured security-alert threshold (`high_or_higher`) and code-quality
     alert threshold (`errors`).

The three CodeQL contexts serve distinct purposes: the GitHub Advanced
Security status reports code-scanning integration state, the two Actions
contexts prove that the configured language analyses ran, and the ruleset
code-scanning rule applies the configured alert thresholds. CodeQL is therefore
**blocking**, not advisory, under the current merge policy.

Do not add every path-scoped CI job as a separate required status context.
The aggregate gate is the single required context for jobs in `ci.yml`.
The title, PR security, and CodeQL checks remain separate because they run in
independent workflows or are enforced by GitHub Advanced Security.

## Aggregate gate contract

`PR Merge Gate` is a pull-request-only job with an unconditional dependency
evaluation (`always()`). It validates the results of all relevant jobs in
`ci.yml`:

- `Change Detection` and `Doc Drift Check` must always succeed.
- `Verification Policy Validation (conditional)` must succeed when planner, risk-to-evidence validator/template, verification-policy, merge-gate policy, or ruleset paths change; it may be skipped for unrelated PRs.
- Backend, frontend, File Engine, and lint jobs must succeed when their
  corresponding path scopes change.
- Backend Coverage generates advisory PHP Clover XML and reports eligible OtterWise upload; GitHub XML artifact retention is not implemented; it does not select or affect the PR Merge Gate. The required backend unit-smoke/ledger and existing E2E gates remain unchanged.
- File Engine coverage must succeed for non-bot File Engine PRs; the existing
  Dependabot/bot coverage exclusion is explicitly allowed.
- Security/platform ownership metadata checks must succeed when their
  respective Auth/AuthZ or observability scopes change. These are reference
  checks, not independent human review.
- `Ledger Baseline Gate` must succeed for ledger, backend, File Engine, or
  infrastructure changes.
- `Pre-E2E Gate` must always succeed. The three Docker E2E jobs must succeed
  when backend, File Engine, or infrastructure paths change. CL-020 Docker E2E retains its VS-001 step and runs the isolated Stage 7E caller-bound acceptance as a second phase.
- A conditional job may be skipped when its path scope does not apply. A
  required job being skipped when its scope does apply fails the aggregate.

The evaluator is implemented in
`scripts/governance/pr-merge-gate.sh`. Keep its path predicates synchronized
with the `changes` job in `ci.yml`. When adding, removing, or renaming a
required validation job, update the evaluator and this document in the same change. Advisory jobs must remain explicitly outside the evaluator.

## Path-scoped CI validation

| Change scope | CI jobs evaluated by `PR Merge Gate` |
| :-- | :-- |
| Every PR | Change Detection; Doc Drift Check; Pre-E2E Gate |
| `backend/**` / PHP files | Test Backend; Lint Backend; Ledger Baseline Gate; all three E2E jobs |
| `frontend/**` / `ui/**` | Test Frontend |
| `file-engine/**` / Go files, or shared create-folder denial fixture | File Engine Go Checks; File Engine Coverage (non-bot PRs); Lint Go code; Ledger Baseline Gate; all three E2E jobs |
| Infrastructure paths | Lint Go code; Sustainability metrics; Ledger Baseline Gate; all three E2E jobs |
| Auth/AuthZ paths | Security ownership metadata reference check |
| Monitoring/observability paths | Platform ownership metadata reference check; Sustainability metrics |
| `docs/capability-ledger.md` | Ledger Baseline Gate |
| Verification planner, verification policy, merge-gate evaluator/tests, branch-rules manifest, or required-check producer workflows | Verification Policy Validation (conditional), evaluated by PR Merge Gate |
| Other documentation | Always-on Doc Drift Check and governance checks |

The detailed change predicates are defined by `tj-actions/changed-files` in
`.github/workflows/ci.yml`; the table is explanatory and does not replace
those predicates. The conditional policy job validates planner/mapping and risk-to-evidence tests,
branch-rules manifest contract, and aggregate-gate tests only when governance
or verification-policy paths change. It is a dependency of the existing
`PR Merge Gate`, not a ninth required status context.

The [Stage 7B risk-to-evidence report](verification/risk-to-evidence.md) is downstream of the existing aggregate gate, reads same-run job results and compares planner/reviewed risk. It is advisory, not a new required context or prerequisite. Completeness failures cannot block or authorize a merge during the observation phase.

## Documentation and ADR drift contract

The always-on `Doc Drift Check` validates the canonical documentation set:

- local Markdown links in the root guides, scoped `AGENTS.md` files, contributor/setup/governance docs, branch-protection mapping, Capability Ledger, and all ADRs;
- documented shell-script paths, resolved against the working directory shown in the command block;
- root/scoped `AGENTS.md` references and nearest-scope precedence;
- exactly one supported lifecycle status per ADR (`Proposed`, `Accepted`, `Superseded`, or `Deprecated`), with decision status kept distinct from implementation maturity;
- freshness of all five generated documentation artifacts (endpoint inventory, route maturity, dashboard references, SDK examples, and policy schema).

`scripts/governance/test-doc-drift-check.sh` exercises the checker against synthetic fixtures for broken links, missing scripts, invalid ADR status, and scoped-guide precedence drift. The PR job runs these self-tests before checking the repository itself.

## Security scan execution policy

The three PR security scan jobs run for every pull request. Their
`continue-on-error` behavior applies only to manual `workflow_dispatch`
runs; pull-request runs remain blocking. Do not describe manual scan
convenience runs as equivalent to the required PR security checks.

## Scheduled promoted-claim validation

Workflow: `.github/workflows/promoted-claim-cadence.yml`.

- Weekly schedule-gated claims: CL-009, CL-070, and CL-072.
- Manual periodic claims: CL-071 and CL-073, dispatched through explicit
  workflow inputs because of their heavier runtime/cost profile.

Promoted claims not covered by per-PR checks must have a scheduled or explicit
periodic/manual evidence path in `docs/capability-ledger.md`.

## Ownership and approval reality

- `.github/OWNERS` and `.github/CODEOWNERS` describe current ownership.
- `docs/ownership-backup-matrix.md` records the single-maintainer limitation.
- The repository currently has one maintainer and no independent reviewer or
  backup maintainer. CODEOWNERS does not create independent approval when the
  PR author is the sole owner.
- Automated checks and adversarial self-review do not replace independent
  human review. Strict reviewer-continuity enforcement remains deferred until
  qualified reviewer coverage exists and the approval behavior is tested.

## Ruleset synchronization

The declarative snapshot is `.github/rulesets/branch-rules.json`. It must
target `refs/heads/main` and require exactly the eight status contexts listed
in **Required merge checks** above. The active GitHub ruleset is a separate
server-side setting; updating this JSON file does not update GitHub by itself.

The live ruleset was last audited on 2026-12-18 and still had 13 required
contexts, including five individual CI jobs already covered by the aggregate.
The checked-in eight-context manifest is the intended post-synchronization
state; do not claim the live ruleset is aligned until the post-merge manual
update and API verification are complete.

After the PR that changes this manifest is merged, update the active repository ruleset
`branch-rules` to match the checked-in manifest:

- Replace the existing 13-context list with the exact eight contexts in
  `.github/rulesets/branch-rules.json`.
- Remove redundant individual CI contexts, including `Lint Go code`,
  `Test Backend`, `File Engine Go Checks`, `Doc Drift Check`, and
  `Ledger Baseline Gate`.
- Use the exact title context `Validate PR Title` (the workflow job's
  configured name); do not configure the stale `title-check` identifier.
- Retain the three PR security scan contexts, `CodeQL`,
  `Analyze (actions)`, and `Analyze (go)`.
- Retain the existing CodeQL code-scanning thresholds, linear-history,
  signature, deletion, non-fast-forward, and pull-request rules unless a
  separately reviewed policy change authorizes altering them.

The GitHub integration available for this work can inspect rulesets but cannot
write their server-side configuration. Therefore the live ruleset update must
be applied by a repository administrator in GitHub Settings after merge, then
verified against the API snapshot and a test PR.

## Quarterly alignment review cadence

At least quarterly, compare this document, `docs/branch-protection-mapping.md`,
`.github/rulesets/branch-rules.json`, workflow job names, and the live GitHub
ruleset. Record the review date and correct any drift.
