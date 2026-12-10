# Branch Protection Mapping

[//]: # (owner: Project Maintainers)
[//]: # (review_cadence: Quarterly)
[//]: # (last_reviewed: 2026-03-03)

This document maps branch-protection requirements for `main` across always-required checks, path-scoped checks, and approval ownership.

## Approval ownership model

Reference files:

- `.github/OWNERS` (current maintainer and future reviewer-readiness metadata)
- `.github/CODEOWNERS` (path ownership hints)
- `docs/ownership-backup-matrix.md` (single-maintainer limitation and activation plan)

Current approval reality:

1. The repository has one maintainer (`@agslima`). The maintainer can review
   and approve changes but cannot independently review their own PR.
2. CODEOWNERS identifies the current path owner; it does not guarantee an
   independent approval.
3. No domain backup or independent reviewer is currently assigned.
4. Independent review will be established when the first contributor joins.
   Strict reviewer validation remains dormant until reviewer coverage is
   sufficient for the enforced scopes and a test PR confirms the behavior.
   The current validator has repository-wide reviewer requirements; do not
   assign a contributor outside their competence just to satisfy them.

## Required checks: always-on

These checks are required regardless of changed paths:

- `doc-drift` (documentation link + governance hygiene drift)
- `governance-hygiene` checks in CI pipeline
- PR security scan gates from `.github/workflows/ci-pr-security-scan.yaml`:
  - `Secret Scan (Gitleaks)`
  - `Trivy Gate (Dependencies)`
  - `Trivy Gate - Misconfig (IaC)`

## CodeQL policy

- CodeQL runs in `.github/workflows/codeql.yml` on `pull_request`, `push` to `main`, and scheduled cadence.
- Current governance policy treats CodeQL as advisory/non-blocking by default (not listed in always-required branch-protection checks).
- If/when promoted to required, add both matrix checks (`Analyze (actions)` and `Analyze (go)`) to required checks and update this document and `docs/governance.md` together.

## Scheduled (non-branch-protection) claim checks

- Workflow: `.github/workflows/promoted-claim-cadence.yml`
- Weekly schedule-gated claim checks:
  - `CL-009` (`CL-009 Demo Console Validation`)
  - `CL-070` (`CL-070 Deployment Realism Validation`)
  - `CL-072` (`CL-072 Security Posture Validation`)
- Manual periodic claim checks (dispatch-only):
  - `CL-071` (`CL-071 Performance Validation (Manual)`)
  - `CL-073` (`CL-073 Onboarding Validation (Manual)`)

These checks are intentionally outside branch-protection required status checks, but are mandatory evidence paths for claim maintenance cadence.

## Required checks: path-scoped

These checks become required when matching paths are touched:

| Path scope | Required checks |
| :-- | :-- |
| `file-engine/**` | `file-engine-dev` (`./file-engine/scripts/dev.sh`), gateway route race test, generated gateway drift check, `lint-go` |
| `file-engine/internal/auth*` | `Security ownership metadata` (reference check only) |
| `monitoring/**`, `observability/**`, `file-engine/internal/observability/**` | `Platform ownership metadata` (reference check only) |
| `backend/**` | Backend scaffold contract checks (`composer validate --strict` + VS-001 syntax/smoke checks) |
| `frontend/**` | Frontend scaffold validation |
| `docs/**` | Doc drift + governance hygiene checks (always-on) |
| `docs/capability-ledger.md` | Maintainer self-review only; independent review unavailable |

Ownership metadata check expectations:

- `Security ownership metadata` and `Platform ownership metadata` are
  documentation/reference checks only. They do not query PR reviews, identify
  the PR author, or enforce approval by an independent person.
- The strict validator at `scripts/governance/check-reviewer-continuity.sh`
  is not wired into CI and is not a required branch-protection context.
- Enable it only after the first independent contributor joins, all domain
  backup and reviewer-group requirements are populated with distinct real
  accounts, and a test PR verifies the approval logic.

## Release-review branch protection audit checklist

At each release cadence review:

1. Confirm all required checks above are configured as branch-protection gates.
2. Confirm path-scoped checks map to current CI workflow jobs.
3. Confirm `.github/OWNERS` and `docs/ownership-backup-matrix.md` remain synchronized.
4. Verify the new-maintainer drill only after an independent contributor
   joins and the drill can genuinely be executed.
5. Confirm the single-maintainer limitation is accurately disclosed; update
   reviewer assignments and validate the strict gate before claiming
   independent approval enforcement.
6. Record the review date by updating `last_reviewed` metadata.
