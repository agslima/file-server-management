# Ownership and Independent Review Readiness

[//]: # (owner: Project Maintainers)
[//]: # (review_cadence: Quarterly)
[//]: # (last_reviewed: 2026-12-10)

## Current maintainer model

The repository currently has one maintainer: Agnaldo Silva Lima (`@agslima`).
There are **no independent reviewers or backup maintainers** today. The same
person cannot independently review their own changes, so the project does not
claim reviewer continuity, reviewer rotation, or independent approval coverage.

| Domain | Primary maintainer | Backup maintainer | Critical scope (CODEOWNERS) | Current review arrangement |
| :-- | :-- | :-- | :-- | :-- |
| Auth/AuthZ | `@agslima` | Not assigned | `/file-engine/internal/auth*`, `/file-engine/internal/authz/**` | Self-review; independent security review unavailable |
| Upload pipeline + scanner | `@agslima` | Not assigned | `/file-engine/internal/services/upload_service.go`, `/file-engine/internal/adapters/security/**` | Self-review; independent domain review unavailable |
| Audit sink + DLQ | `@agslima` | Not assigned | `/file-engine/internal/app/tasks/audit_*`, `scripts/drills/audit_sink_catchup_drill.sh` | Self-review; independent domain review unavailable |
| Observability/alerts/drills | `@agslima` | Not assigned | `/monitoring/**`, `/observability/**`, `/file-engine/internal/observability/**` | Self-review; independent platform review unavailable |
| Governance controls | `@agslima` | Not assigned | `/docs/capability-ledger.md`, `/docs/governance.md`, `/docs/branch-protection-mapping.md` | Self-review; independent governance review unavailable |

## Current review controls

- `.github/CODEOWNERS` identifies the current path owner. It does not provide
  independent approval when the PR author is also the sole owner.
- CI security/platform ownership jobs validate documentation references only;
  they do not inspect PR approvals or enforce reviewer assignment.
- `scripts/governance/check-reviewer-continuity.sh` is the strict validator.
  It is intentionally **not wired into CI** because independent reviewers
  and backups do not yet exist.
- The former root-level PR-time script with hard-coded reviewer identities
  has been retired; it did not establish independent review.

## Activation plan: first independent contributor

Independent review will begin when the project has its first contributor who
can review changes independently of the PR author. Initial coverage will be
limited to the domains for which that contributor has agreed scope and
demonstrable competence; uncovered domains will remain explicitly unstaffed.

Before enabling strict CI enforcement:

1. Confirm the contributor is a distinct GitHub identity and is not the PR
   author for the change being reviewed.
2. Agree on the contributor's review scope and technical competence; do not
   automatically assign every security/platform domain.
3. Add real, distinct backups to applicable `.github/OWNERS` domain entries
   and populate reviewer groups with actual people.
4. Start by requiring an independent approval only for the contributor's
   assigned review scope. Do not imply coverage for other domains.
5. The current strict validator has a repository-wide requirement: a distinct
   backup for every listed domain and at least two identities in each
   security, platform, and maintainers group. A first contributor may not
   satisfy that bar. Do not assign them outside their competence merely to
   make the script pass.
6. Before CI activation, either recruit enough qualified reviewers to meet
   the validator as written, or redesign it to enforce independent approval
   for the changed critical scope while accurately reporting uncovered
   domains. Test the chosen behavior in a PR before making it required.
7. Update CODEOWNERS, this matrix, governance documentation, and branch
   protection mapping together.

Until those prerequisites are met, critical changes receive maintainer
self-review plus automated tests, static analysis, security scans, and
documented adversarial review. These reduce technical risk but do not replace
independent human review. Disclose the limitation in PR handoffs and releases.

## Review expectations after activation

- The primary maintainer remains accountable for merge readiness and
  Capability Ledger evidence.
- Request an independent reviewer for changes within their assigned domain.
- The reviewer must be distinct from the PR author.
- Add additional reviewers when risk, complexity, or domain boundaries justify
  them; do not create nominal reviewer groups without real coverage.
- Reassess assignments quarterly and whenever a contributor joins or leaves.
