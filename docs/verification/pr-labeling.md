# Automated PR labeling

## Purpose and authority

The PR label workflow turns the existing risk-driven verification plan into advisory triage labels. It does not introduce a second risk classifier, change merge requirements, select or execute verification jobs, or claim that planned checks ran.

The source of classification remains:

- docs/verification/change-mapping.json
- scripts/governance/verification_plan.py

The API adapter is scripts/governance/verification_plan_from_api.py. It normalizes GitHub PR file metadata and delegates all classification to the canonical Stage 6C build_plan implementation. The label plan and reconciler remain deterministic transformations:

- scripts/governance/pr_label_plan.py
- scripts/governance/pr_label_reconcile.py

Only confirmed affected_invariants become invariant: labels. Potentially affected invariants remain review candidates and are never represented as confirmed impact. Unmapped paths produce triage: unmapped-paths and retain the planner's conservative risk fallback.

## Label ownership

The bot owns only these reserved namespaces:

- area:
- size:
- profile:
- invariant:
- triage:

The bot reconciles labels in those namespaces and preserves every label outside them. A human-added label inside a reserved namespace is considered bot-managed and may be removed when it is no longer desired; maintainers should reserve these prefixes for automation.

Size is additions plus deletions: XS (<10), S (<50), M (<200), L (<500), and XL (500 or more).

## Required label catalog

The canonical definitions, including exact names, descriptions, and colors, live in docs/verification/pr-label-catalog.json. The contract test python3 scripts/governance/test_pr_label_catalog.py checks that the manifest remains aligned with the Stage 6C area catalog, the six normative invariant IDs, and the label planner's size/profile/triage vocabulary.

The catalog contains 28 reserved labels: 12 area labels, 5 size labels, 4 profile labels, 6 invariant labels, and 1 triage label.

Provisioning is a separate, manually dispatched operation through .github/workflows/provision-pr-label-catalog.yml. The operator must type PROVISION. The workflow validates the manifest, mints a repository-scoped yuk1otoko App token with issues: write only, creates missing labels, and verifies the resulting catalog. Matching existing definitions are left unchanged. If an existing reserved label has a different color or description, the workflow fails rather than silently overwriting it. It never renames or deletes labels.

Merge the catalog PR into main, then dispatch Provision PR Label Catalog from main with the explicit confirmation. Keep PR_LABEL_WRITES_ENABLED unset until provisioning has completed and the dry-run reconciliation preview has been reviewed.

## Workflow trust boundary

The workflow is scoped to pull requests targeting main and uses pull_request_target so the workflow definition and checked-out code come from the trusted PR base revision. It checks out only the event's base SHA, which is validated against the current PR base SHA through the GitHub API.

The workflow does not fetch refs/pull/<number>/head, check out the PR head, execute PR scripts, load PR configuration, or install PR dependencies. Instead, it asks GitHub for changed-file metadata (filename, status, and previous_filename for renames), validates the response against the PR's changed_files count and current head/base SHAs, and passes only those selected fields to the Stage 6C API adapter. The REST response may include a patch field; the workflow discards it and does not persist or pass patch text to the planner. The adapter validates paths and statuses and delegates to the existing Stage 6C classifier. No PR-head Git objects are placed in the privileged runner's Git object database.

The GitHub REST list-pull-request-files endpoint has a documented maximum of 3,000 files. The workflow fails closed when the PR reaches that limit, when the returned file count does not match changed_files, or when the PR head/base changes while metadata is being read. It does not attempt a partial classification.

The workflow then:
1. runs the Stage 6C classifier using the trusted base revision's mapping policy;
2. generates the deterministic advisory label plan;
3. publishes the desired labels and, while writes are disabled, a read-only reconciliation preview;
4. only when explicitly enabled, checks the current PR head and label catalog before writing;
5. adds desired labels before removing stale bot-owned labels, re-reading the current PR head before writes.

The per-PR concurrency group serializes runs. The workflow does not react to labeled or unlabeled events, preventing self-trigger loops. GitHub's label API does not offer a conditional write tied to a PR head SHA, so a small race remains between a final SHA read and the label API call. The next synchronize/reopen event reconciles any stale state.

## Authentication and enablement

Read operations use the workflow's GITHUB_TOKEN with only contents: read, pull-requests: read, and issues: read.

Writes use the repository-installed yuk1otoko GitHub App token, scoped to this repository and issues: write only. The workflow uses the existing BOT_APP_ID and BOT_PRIVATE_KEY secrets. Token creation fails closed; there is no fallback to a broader GITHUB_TOKEN.

Writes are disabled by default. The repository variable PR_LABEL_WRITES_ENABLED must be set to the exact string true to mint the App token and enable writes. Keep it unset/false until:

- every possible label emitted by the planner has been provisioned;
- the installed App permission and secrets have been re-checked;
- the workflow has been reviewed on its target base branch;
- a controlled pilot has confirmed correct additions, stale-label removals, human-label preservation, and stale-SHA abort behavior.

When the catalog is incomplete, the workflow fails before mutating any labels. The workflow does not create labels automatically.

## Rollout and operational limitations

- pull_request_target runs the workflow version present on the PR's base branch. This workflow is deliberately scoped to main; a PR that introduces it cannot use it to validate itself, and it becomes active for later PR events targeting main after the full Stage 6D dependency chain is merged there.
- Stacked Stage 6D PRs must be merged in dependency order. Keep the workflow in dry-run mode during the initial rollout.
- Labels are triage metadata only. They do not prove that a test, review, mutation campaign, or formal assurance activity executed or passed.
- The workflow does not modify CODEOWNERS, branch protection, required checks, or the existing CI graph.
