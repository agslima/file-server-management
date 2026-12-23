# ADR 0001: Use ADRs to Lock Architecture Decisions

- Status: Accepted
- Date: 2026-01-28

## Status semantics

- **Proposed** — the decision is under review and is not yet the repository's adopted architectural direction.
- **Accepted** — the decision is adopted as the current architectural direction. This does **not** assert that every consequence or implementation detail is complete; implementation maturity is tracked separately in `docs/capability-ledger.md`.
- **Superseded** — a later accepted ADR replaces this decision; include a link to the superseding ADR.
- **Deprecated** — the decision is no longer recommended, but no direct replacement is recorded.

ADR status records the lifecycle of the decision, not the implementation status of the capability. Do not change an ADR to Accepted merely because a partial implementation exists.

## Context

Early ambiguity in protocols, trust boundaries, and operational choices increases risk and rework.

## Decision

Document significant architectural decisions as ADRs in `docs/adr/`. Any change that affects the context below requires an ADR:

- trust boundaries,
- data flow contracts,
- security posture,
- operational scalability

## Consequences

- Clarity and onboarding
- Creates an auditable record of design rationale
- Adds lightweight process overhead

## Alternatives considered

- Rely on tribal knowledge (rejected)
- Use a single evolving architecture doc only (rejected)
