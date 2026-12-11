# AGENTS.md — GitHub Governance Working Guide

Scope: this file applies to repository automation and governance assets under `.github/`, including workflows, actions, ownership metadata, rulesets, and pull-request templates.

## Instruction precedence and sources of truth

- The repository-root `AGENTS.md` applies to all repository work.
- This guide adds GitHub-specific rules; it does not override repository-wide security or architectural invariants.
- [Verification Strategy](../docs/verification/README.md) is the entry point and navigation map for the repository's verification architecture.
- [Risk Profiles](../docs/verification/risk-profiles.md), [The Gauntlet](../docs/verification/gauntlet.md), [Adversarial Review](../docs/verification/adversarial-review.md), and [Multi-Agent Workflows](../docs/verification/agent-workflows.md) define risk selection, evidence depth, review, and role handoffs.
- [Critical Domain Invariants](../docs/verification/invariants.md) defines the guarantees that changes may affect; [Formal Methods](../docs/verification/formal-methods.md) defines modeling and assurance boundaries.
- This guide and the PR template collect repository-governance evidence; neither redefines the canonical verification policies.
- [Capability Ledger](../docs/capability-ledger.md) remains the only source of truth for capability status and claim-to-evidence traceability.
- [Threat Model](../docs/threat-model.md) remains authoritative for assets, threats, trust boundaries, and threat/control analysis.
- [Branch Protection Mapping](../docs/branch-protection-mapping.md), [Governance](../docs/governance.md), and `.github/OWNERS` describe current governance configuration and ownership reality.

## Workflow and permission safety

When changing GitHub Actions workflows, reusable workflows, composite actions, or automation:

- Apply least privilege to `GITHUB_TOKEN` and other credentials; grant permissions at the narrowest practical job or workflow scope.
- Treat pull-request code, issue content, branch names, artifacts, caches, and downloaded dependencies as untrusted inputs.
- Avoid executing untrusted code in privileged contexts, especially `pull_request_target`; do not check out or execute fork-controlled code with write-capable credentials.
- Pin third-party actions to reviewed immutable commit SHAs where repository policy and platform behavior permit; document justified exceptions.
- Do not expose secrets to untrusted pull requests, print credentials, or pass secrets through command-line arguments unnecessarily.
- Validate workflow expressions, shell interpolation, artifact paths, cache keys, and generated outputs against injection, path traversal, and cross-run contamination.
- Preserve required checks and branch-protection intent. Never weaken, bypass, or rename a required check without an explicit governance review and corresponding documentation update.
- Do not add permissions, deployment authority, secret access, or automatic merge behavior merely for convenience.

## Governance metadata

- Keep `.github/OWNERS`, CODEOWNERS, branch-protection mapping, ruleset artifacts, and governance documentation consistent.
- Do not represent the sole maintainer as their own independent backup or reviewer.
- Do not create approval requirements that the repository cannot currently satisfy. Record reviewer availability honestly.
- Changes to ownership, approval policy, required checks, or branch protection must be treated as governance changes and reviewed against actual contributor availability.

## Pull-request template and verification evidence

The pull-request template should collect, not redefine, the canonical verification policy.

- Use the R0–R3 risk profiles and corresponding minimum L1–L4 Gauntlet levels; do not use a competing risk scale.
- Record affected Capability Ledger claim IDs and invariant IDs where applicable.
- Distinguish checks that passed, failed, were not run, were blocked, or were not applicable.
- Record exact commands/workflows and observed results; a configured workflow or listed command is not execution evidence.
- Disclose implementation/review/verification role overlap, unavailable independent human review, and material limitations.
- Include adversarial-review findings and dispositions, then identify revalidation after remediation.
- Keep the PR handoff aligned with the canonical [multi-agent workflow](../docs/verification/agent-workflows.md). Do not create a separate findings or capability registry.

## Validation expectations

For governance changes:

1. Inspect the complete workflow/template/metadata diff and all referenced paths.
2. Check workflow syntax and expression/permission changes with existing repository validators when applicable.
3. Verify required-check names and ownership references against current workflow configuration.
4. Run existing governance, ownership, documentation-drift, and architecture-conformance checks when the change affects them.
5. Report exact checks and results. Do not claim a validator or CI run that was not executed.

Do not introduce new CI jobs, mandatory tools, numeric quality thresholds, or merge gates through this guide alone. Any such change requires a separate, explicitly reviewed proposal.
