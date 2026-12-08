# Ownership Backup Matrix

[//]: # (owner: Project Maintainers)
[//]: # (review_cadence: Quarterly)
[//]: # (last_reviewed: 2026-03-03)

Named primary and backup maintainers for core domains to reduce concentration risk.

## Domain maintainers

| Domain | Primary maintainer | Backup maintainer | Critical scope (CODEOWNERS) | Reviewer continuity gate |
| :-- | :-- | :-- | :-- | :-- |
| Auth/AuthZ | Agnaldo Silva Lima (`@agslima`) | Unassigned | `/file-engine/internal/auth*`, `/file-engine/internal/authz/**` | Approval gate temporarily disabled |
| Upload pipeline + scanner | Agnaldo Silva Lima (`@agslima`) | Beatriz Santos (`@beatrizsantos`) | `/file-engine/internal/services/upload_service.go`, `/file-engine/internal/adapters/security/**` | Approval gate temporarily disabled |
| Audit sink + DLQ | Agnaldo Silva Lima (`@agslima`) | Rafael Pires (`@rafaelpires`) | `/file-engine/internal/app/tasks/audit_*`, `scripts/drills/audit_sink_catchup_drill.sh` | Approval gate temporarily disabled |
| Observability/alerts/drills | Agnaldo Silva Lima (`@agslima`) | Marina Costa (`@marinacosta`) | `/monitoring/**`, `/observability/**`, `/file-engine/internal/observability/**` | Approval gate temporarily disabled |
| Governance controls | Agnaldo Silva Lima (`@agslima`) | Thiago Oliveira (`@thiagooliveira`) | `/docs/capability-ledger.md`, `/docs/governance.md`, `/docs/branch-protection-mapping.md` | Approval gate temporarily disabled |

## Review expectations

1. Primary maintainer owns merge readiness and capability promotion evidence.
2. Backup maintainer must be requested on PRs touching their domain scope.
3. CI reviewer continuity checks block merge when critical path approvals are missing or collapse to a single reviewer identity across required groups.
4. Quarterly review rotates backup reviewer assignment for at least one domain to prevent single-person lock-in.
