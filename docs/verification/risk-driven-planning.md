# Risk-Driven Verification Planning

[//]: # (owner: Engineering Governance)
[//]: # (review_cadence: Per release)
[//]: # (last_reviewed: 2026-12-25)

## Purpose

To introduce deterministic, explainable planning from a pull-request diff to affected invariant domains, a minimum risk profile, a cumulative Gauntlet level, and verification activities. The planner is a recommendation and traceability aid; it is not an authorization engine, a capability-status ledger, or a merge gate.

The machine-readable path mapping is [`change-mapping.json`](change-mapping.json). The planner consumes that policy and the canonical invariant catalogue in [`invariants.md`](invariants.md). The [Capability Ledger](../capability-ledger.md) remains authoritative for implementation claims, runnable validations, execution cadence, and evidence.

Run the planner locally after fetching both commits:

```bash
python3 scripts/governance/verification_plan.py \
  --base <BASE_COMMIT_SHA> \
  --head <HEAD_COMMIT_SHA> \
  --output-json verification-plan.json \
  --summary-file verification-plan.md
python3 -m unittest scripts/governance/test_verification_plan.py -v
```

The CLI requires full commit SHAs and fails if either revision or the diff is unavailable.

## Deterministic classification contract

1. Read changed paths from a three-dot base/head diff, preserving change status.
2. For each changed path, evaluate every matching mapping rule. Rules are additive; a specific match never erases a broader match.
3. Resolve the highest applicable risk profile across all matched rules and all changed paths: R3 > R2 > R1 > R0.
4. Resolve the Gauntlet level from the canonical risk-profile policy: R0→L1, R1→L2, R2→L3, R3→L4. Levels are cumulative.
5. Union all matched invariant IDs and verification activity IDs; deduplicate and sort output for reproducibility.
6. Classify both sides of a rename. A deleted path is classified using the deleted path. A rename, deletion, or copy must not evade a rule by changing the destination name.
7. Broad component catch-all rules preserve their baseline checks but do not count as explicit mappings. If a path matches only catch-all rules—or no rule at all—apply the conservative R3/L4 fallback. Mark invariant assessment as incomplete and identify all six invariant domains as candidates for reviewer triage; do not falsely claim that every invariant is definitely affected.
8. If the diff cannot be read or parsed, fail the planner. Do not silently produce an empty or low-risk plan.
9. Unknown, malformed, or future risk/check identifiers are errors, not reasons to drop requirements.

## Risk and invariant resolution

The planner uses the existing R0–R3 and L1–L4 policy; it does not invent a numeric score. A change may match multiple rules and affect multiple invariants. The highest profile wins while all mapped invariant IDs and verification activities are retained.

Path mapping is intentionally conservative and cannot infer semantic impact from code content. A mapped path is a review prompt, not proof that the listed invariant is affected or that a check proves it. Reviewers must add or correct invariant IDs when the code-level change crosses a boundary not represented by the path rules.

The fallback is R3/L4 because an unmapped path must never reduce the verification depth. Its candidate invariant list is a triage set, not an assertion of actual impact. New repository areas and new subpackages should receive explicit mappings after review rather than relying indefinitely on catch-all fallback.

## Scanner configuration and deployment

Use exact paths for the reviewed scanner adapters, API container, deployment examples, local checks and operator guidance. A new sibling file still needs review. Inspect its callers, tests and deployment role before adding a rule. Test the path alone because an aggregate R3 result can conceal a missing rule.

- **Scanner adapters and tests (R3/L4).** Scanner selection and verdicts affect publication (`INV-LIFECYCLE`) and commit visibility (`INV-MUTATION`). Review CL-079 for configuration, CL-033 and CL-040 for verdict handling, and CL-047 for the public upload contract. The development stub checks filenames. A successful stub scenario provides no evidence of content identity or scanner authenticity.
- **API container (R3/L4).** Production wiring also selects the tenant resolver, JWT verifier, ACL store, storage root and audit emitter. Review all six domains. The container tests currently cover scanner policy and tenant resolution, so their mapping is narrower.
- **Deployment (R3/L4 for stage and production, R2/L3 for development).** The production-like templates also configure identity, storage and audit. Compare scanner settings with CL-079 separately from the CL-070 runtime wiring checks. The development rule adds upload review to existing Compose and kind rules. An environment example or kind manifest alone does not trigger the Compose E2E jobs.
- **Validation and operations (R2/L3).** Review changes to the File Engine guardrail against CL-007 and CL-079, the deployment contract against CL-070 and CL-079, and the malware runbook against CL-043 and CL-051. Check that recovery keeps unverified content quarantined and cleanup stays outside published tenant paths.

Escalate to R3/L4 if a fixture, procedure or policy change could permit unscanned publication. Keep the bounded model activity scoped to the model inputs. Check implementation conformance separately against the [scan-gate assumptions](upload-scan-gate-conformance.md). The [Capability Ledger](../capability-ledger.md) owns each claim's status and validation commands.

## Verification activity catalog

Each planned activity carries an availability classification:

- `automated_existing`: an existing workflow/job or test path is known to execute it.
- `automated_diagnostic`: automation reports useful evidence but is not a quality guarantee or independent gate.
- `automated_advisory`: existing automation runs outside the required merge gate.
- `partial_existing`: focused evidence exists, but it does not establish the full invariant.
- `partial_manual`: a human review or limited test is needed because automation is incomplete.
- `manual_required`: the activity is a human review/assurance obligation.
  
The planner reports availability; it does not assert that any activity ran for the current PR. The CI report must distinguish recommendations from actual workflow outcomes. Fuzzing, mutation analysis, and the upload scan-gate model are advisory; coverage is diagnostic. The model-check job validates only the bounded TLA+ model and its negative control. It does not automate Go/PHP implementation-conformance verification. See Evidence Operations (evidence-operations.md) for ownership, failure handling, reruns, timeouts, and artifact retention.

## Rollout and safety boundaries

- Phase 1: deterministic local planner and adversarial unit fixtures; no CI changes.
- Phase 2: report-only job in the existing pull-request CI workflow that uploads JSON and Markdown plans; it is intentionally excluded from the PR Merge Gate dependencies.
- Phase 3: compare planned activities with actual workflow/job outcomes and review false positives/false negatives over multiple PRs.
- Stage 7B: [risk-to-evidence observation](risk-to-evidence.md) consumes the trusted-base classification, reviewed semantic risk and actual same-run job conclusions; it reports scoped completeness without changing the merge gate. The maximum of planner and reviewed risk is the floor.
- Phase 4: only after evidence and an explicit governance decision, consider targeted required checks. Do not automatically promote planner recommendations into required status checks.

The planner must never modify, skip, downgrade, or replace existing CI jobs. It has read-only repository permissions, emits a report, and does not make merge decisions. Unknown paths, parser failures, missing base commits, and invalid policy fail closed by producing an error or conservative fallback—not by producing fewer checks.

## Adversarial acceptance cases

The test suite must cover:

- one mapped low-risk change;
- a critical authorization or path change;
- a multi-path change whose highest risk wins and whose invariant/check sets are unioned;
- one path matching both broad and specific rules;
- deleted files and both sides of a rename;
- an unmapped path combined with an otherwise low-risk path;
- an empty diff;
- malformed name-status records, missing commits, and invalid mapping identifiers.

## Explicit non-goals

To introduce a universal risk score, a new capability ledger, automatic risk approval, automatic reviewer assignment, required-check changes, global coverage/mutation thresholds, a Gherkin framework, or a claim that all invariant checks are automated.
