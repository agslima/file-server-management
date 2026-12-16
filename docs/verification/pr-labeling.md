# Automated PR labeling

## Purpose and authority

The PR label workflow turns the existing Stage 6C risk-driven verification plan into advisory triage labels. It does not introduce a second risk classifier, change merge requirements, select or execute verification jobs, or claim that planned checks ran.

The source of classification remains:

- `docs/verification/change-mapping.json`
- `scripts/governance/verification_plan.py`

The label plan and reconciler are deterministic transformations:

- `scripts/governance/pr_label_plan.py`
- `scripts/governance/pr_label_reconcile.py`

Only the confirmed `affected_invariants` become `invariant:` labels. The planner's `potentially_affected_invariants` remain review candidates and are never represented as confirmed impact. Unmapped paths produce `triage: unmapped-paths` and retain the planner's conservative risk fallback.

## Label ownership

The bot owns only these reserved namespaces:

- `area:`
- `size:`
- `profile:`
- `invariant:`
- `triage:`

The bot reconciles labels in those namespaces and preserves every label outside them. A human-added label inside a reserved namespace is considered bot-managed and may be removed when it is no longer desired; maintainers should reserve these prefixes for automation.

Labels use the current planner vocabulary, for example:

- `area: backend`
- `size: M`
- `profile: R2 / L3`
- `invariant: INV-AUTHZ`
- `triage: unmapped-paths`

Size is additions plus deletions: XS (<10), S (<50), M (<200), L (<500), and XL (500 or more).

## Required label catalog

The canonical definitions, including exact names, descriptions, and colors, live in `docs/verification/pr-label-catalog.json`. The contract test `python3 -m unittest scripts/governance/test_pr_label_catalog.py` checks that the manifest remains aligned with the Stage 6C area catalog, the six normative invariant IDs, and the label planner's size/profile/triage vocabulary.

The catalog contains 28 reserved labels:

- 12 `area:` labels from the Stage 6C `area_catalog`;
- 5 `size:` labels;
- 4 `profile:` labels;
- 6 `invariant:` labels;
- 1 `triage:` label.

Provisioning is a separate, manually dispatched operation through `.github/workflows/provision-pr-label-catalog.yml`. The operator must type `PROVISION`. The workflow validates the manifest, mints a repository-scoped `yuk1otoko` App token with `issues: write` only, creates missing labels, and verifies the resulting catalog. It is idempotent: matching existing definitions are left unchanged. If an existing reserved label has different color or description, the workflow fails rather than silently overwriting it. It never renames or deletes labels.

The provisioning workflow is deliberately not triggered by PR events. Merge the catalog PR to the intended default branch, then dispatch **Provision PR Label Catalog** from that branch with the explicit confirmation. Keep `PR_LABEL_WRITES_ENABLED` unset until provisioning has completed and the dry-run reconciliation preview has been reviewed.

## Workflow trust boundary

The workflow is scoped to pull requests targeting `main` and uses `pull_request_target` so the workflow definition and checked-out code come from the trusted PR base revision. This ensures the Stage 6C planner and Stage 6D labeling tools are present on the trusted base before the workflow runs. It never checks out, imports, sources, or executes code from the PR head. The PR head is fetched only as Git object data so the Stage 6C planner can inspect the diff.

The workflow:

1. checks out the event's base SHA;
2. fetches `refs/pull/<number>/head` and verifies it matches the event head SHA;
3. runs the Stage 6C planner and the deterministic label planner;
4. publishes the desired labels and, while writes are disabled, a read-only reconciliation preview (proposed additions/removals, preserved human labels, and missing catalog labels);
5. only when explicitly enabled, checks the current PR head and label catalog before writing;
6. adds desired labels before removing stale bot-owned labels, re-reading the current PR head before writes.

The per-PR concurrency group serializes runs. The workflow does not react to `labeled` or `unlabeled` events, preventing self-trigger loops. GitHub's label API does not offer a conditional write tied to a PR head SHA, so a small race remains between a final SHA read and the label API call. The next synchronize/reopen event reconciles any stale state.

## Authentication and enablement

Read operations use the workflow's `GITHUB_TOKEN` with only `contents: read`, `pull-requests: read`, and `issues: read`.

Writes use the repository-installed `yuk1otoko` GitHub App token, scoped to this repository and `issues: write` only. The workflow uses the existing `BOT_APP_ID` and `BOT_PRIVATE_KEY` secrets. Token creation fails closed; there is no fallback to a broader `GITHUB_TOKEN`.

**Writes are disabled by default.** The repository variable `PR_LABEL_WRITES_ENABLED` must be set to the exact string `true` to mint the App token and enable writes. Keep it unset/false until:

- every possible label emitted by the planner has been provisioned in the repository;
- the installed App permission and secrets have been re-checked;
- the workflow has been reviewed on its target base branch;
- a controlled pilot has confirmed correct additions, stale-label removals, human-label preservation, and stale-SHA abort behavior.

When the catalog is incomplete, the workflow fails before any label mutation. The workflow does not create labels automatically.

## Rollout and operational limitations

- `pull_request_target` runs the workflow version present on the PR's base branch. This workflow is deliberately scoped to `main`; a PR that introduces it cannot use it to validate itself, and it becomes active for later PR events targeting `main` after the full Stage 6D dependency chain is merged there.
- Stacked Stage 6D PRs must be merged in dependency order. Keep the workflow in dry-run mode during the initial rollout.
- Labels are triage metadata only. They are not proof that a test, review, mutation campaign, or formal assurance activity executed or passed.
- The workflow does not modify CODEOWNERS, branch protection, required checks, or the existing CI graph.
