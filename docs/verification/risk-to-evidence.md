# Stage 7B — Risk-to-evidence observation

[//]: # (owner: Engineering Governance)
[//]: # (review_cadence: Per release)
[//]: # (last_reviewed: 2026-12-31)

This is the **report-only first increment** of risk-to-evidence enforcement. It connects the existing [planner](risk-driven-planning.md), [Gauntlet](gauntlet.md), [risk profiles](risk-profiles.md) and [Capability Ledger](../capability-ledger.md) to a revision-bound assurance record. It does not select jobs dynamically, authorize a merge, promote a claim, or add a required status context.

## Effective risk and scope

The existing path classifier is the floor. Effective risk is the higher of its recommended profile and the reviewed semantic profile; the existing R0→L1 through R3→L4 mapping is cumulative. A lower reviewed profile requires a rationale and never reduces the floor. Unknown paths retain the conservative R3/L4 floor. Candidate invariant IDs remain triage candidates until semantically reviewed; report mapped, candidate and reviewer-confirmed IDs separately.

The first observation scope is effective **R3/L4**. The reviewer can escalate a mapped lower-risk change into that scope. The validator checks that a reviewer risk declaration exists even for lower-risk PRs; a missing or malformed declaration is inconclusive, not automatically low risk. A well-formed lower-risk declaration is outside the pilot, not a waiver of the ordinary Gauntlet or required checks. No new classifier, labels-as-evidence, or blanket command/mutation/model requirement is introduced.

## Machine-readable assurance record

Add exactly one fenced block of language `fsm-assurance` to the PR description. Use the current full PR base and head commit SHAs (not the synthetic merge SHA). Update the block after base/head changes. Use the existing ledger's claim IDs; for a new claim not present in the base ledger, explain its proposed addition and use supporting base claim IDs where applicable. Empty ID arrays are allowed only with meaningful human rationale; the validator checks shape and known IDs, not semantic sufficiency. Report both the implemented scope and limitations. An independent human reviewer is not required to exist for this report; disclose role overlap and availability honestly. A declaration of independent review is not a verified approval.

The following is a **template, not passing evidence**. Fill all fields with actual review/evidence. Use an existing CI job ID only to reference an observed same-run job (for example, `cl020-e2e` or `upload-scan-gate-model`), or null for a local/manual/external record. A job conclusion alone does not validate the scope of the reference. Do not include credentials, tokens, sensitive data or large log excerpts.

```fsm-assurance
{
  "schema_version": 1,
  "base": "",
  "head": "",
  "reviewed_risk": "R3",
  "risk_rationale": "",
  "invariant_ids": [],
  "invariant_triage": "",
  "claim_ids": [],
  "claim_rationale": "",
  "review": {
    "roles": "",
    "independent_human": "unavailable",
    "limitations": ""
  },
  "assurance": {
    "claim": "",
    "argument": "",
    "assumptions": "",
    "limitations": "",
    "acceptance": ""
  },
  "evidence": {
    "behavioral_acceptance": {"outcome": "inconclusive", "reference": "", "rationale": "", "ci_job": null},
    "adversarial_testing": {"outcome": "inconclusive", "reference": "", "rationale": "", "ci_job": null},
    "adversarial_review": {"outcome": "inconclusive", "reference": "", "rationale": "", "ci_job": null},
    "invariant_assurance": {"outcome": "inconclusive", "reference": "", "rationale": "", "ci_job": null},
    "implementation_conformance": {"outcome": "inconclusive", "reference": "", "rationale": "", "ci_job": null},
    "model_analysis": {"outcome": "inconclusive", "reference": "", "rationale": "", "ci_job": null}
  }
}
```

For all risk profiles use the record's review metadata and rationale. For effective R0–R2 the two R3-specific `assurance` and `evidence` objects may be empty. For R3, the assurance fields link the bounded claim, argument, environmental assumptions, limitations and residual-risk/acceptance disposition; all six evidence rows are required. `independent_human` is either `unavailable` or `declared_performed`; describe the actual review method and roles. `acceptance` may state that maintainer acceptance is pending; it is not impersonation of a maintainer decision.

| Requirement | Level | Evidence or disposition | Justified N/A allowed? |
| --- | --- | --- | --- |
| Aggregate gate observation | L1 and existing path-scoped gates | Actual same-workflow `pr-merge-gate` job result, supplied by CI (not the PR record) | No |
| Behavioral acceptance | L2 | Contract/acceptance tests and observed outcome | Yes, with scope rationale |
| Adversarial testing | L3 | Negative, failure, boundary or adversarial test and result | Yes, if no applicable behavior |
| Adversarial review | L3 | Review method, findings/dispositions and revalidation pointer | No |
| Invariant assurance | L4 | Explicit bounded claim and argument under assumptions, counterexamples and limitations | No |
| Implementation conformance | L4 | Enforcement points and executable evidence independently of model results | Yes, if genuinely no implementation/model-to-code claim |
| Model analysis | L4 where appropriate | Specific model, scope, tool, controls and result | Yes, when not applicable or not justified |

The four dispositions are `pass`, `fail`, `inconclusive` and `justified_na`. A pass requires a nonempty evidence reference and rationale; an N/A requires a reason, and may not waive the review or invariant argument. A failed cited CI job cannot be declared passed; a skipped, cancelled or missing cited job is inconclusive. Only the selected model-analysis row may cite the upload model job. The aggregate gate is not itself scoped implementation evidence. A manual declaration remains **unverified** even with a plausible reference; the report does not fetch external links or certify the argument. A completeness pass means the required fields/dispositions are present and no checked contradiction/failure remains; it is neither a proof nor human acceptance. See [Formal Methods](formal-methods.md) for model versus implementation assurance.

## CI observation and trust boundary

The `Risk-to-Evidence Report (advisory)` job in `.github/workflows/ci.yml` runs after the existing aggregate gate and component/advisory CI jobs on PRs to main. It verifies the checkout is the synthetic merge with the exact event base/head parents, classifies using a detached **base** worktree, and reads the existing ledger and invariant catalogue from that worktree. It executes the base validator once present; on the introducing PR only, the absent base validator falls back to the candidate, explicitly tagged `candidate_bootstrap`. This is not evidence that a subsequent trusted-base pilot ran.

The job has read-only contents and PR permissions, no secrets, no credential persistence and no PR-target execution. PR body is parsed as data, never interpolated into commands. The job reads current PR metadata after prerequisite jobs finish and refuses stale/closed/mismatched PRs; the record is bound to base/head and report records PR number, tested synthetic merge, workflow run/attempt, validator origin and body SHA-256. It observes only same-workflow job conclusions supplied by `needs`; the other seven required contexts are not inferred from the aggregate gate. Inspect those independently. Job-only reruns can reuse earlier successful prerequisite conclusions in the same run; the attempt number does not assert that every prerequisite reran. Skips are recorded as skips; the existing aggregate gate owns applicability. Change to the CI workflow itself remains a trust-boundary review subject; PR-run output is not an independent trust anchor.

The Linux reporter accepts no CLI arguments. CI starts it in the runner-provided `RUNNER_TEMP` with fixed input and output names. It reads the four JSON inputs there and only the ledger and invariant catalogue under `risk-evidence-base/docs`. Reads require single-link regular files without symlink traversal. Outputs are created exclusively. Use a fresh directory per attempt. A failed producer suppresses publication of partial files. This assumes a trusted runner and environment, a private job directory and no hostile concurrent writer. The bootstrap validator and its sibling planner import still come from the candidate checkout. The origin tag describes validator selection only.

The report publishes the plan plus JSON/Markdown report for 30 days, scoped to the run/attempt. A failed job, invalid or absent artifact is inconclusive; job success means the report was produced, not that its completeness disposition passed. No raw PR body is uploaded; bounded record fields are included in the report. PR-description edits do not trigger all CI again. If the same base/head remains current, rerun the advisory report job after updating the record; the job reads the latest body and rechecks revisions. On changed commits, use the new PR run, not old evidence. Avoid copying claims from a historical SHA without explaining their scope.

## Bounded assurance and rollout

- **Claim:** no usable lower-risk conclusion from a missing, malformed, stale or incompatible record; the effective risk cannot be lower than either valid risk input. A required observed gate failure or nonpassing cited result is never overwritten by a manual pass.
- **Argument:** strictly parse the single JSON block and validate identities, canonical ID vocabulary and outcome enum; compute max using the canonical planner rank; independently observe same-run job results; preserve nonpassing outcomes; segregate model analysis and implementation conformance. Unknown inputs remain inconclusive. The report has no dependency edge into the aggregate gate.
- **Assumptions:** GitHub event/run/job metadata, base revision integrity, trusted base classifier/validator, CI execution and the documented review roles are accurately represented. A PR can propose changes to its own workflow; no automated assertion that it cannot manipulate candidate evidence.
- **Limits:** content validity of evidence links, review independence, actual global authorization, formal proof and cross-workflow status context provenance are not established by the report. No model/proof, new mandatory tool or coverage/mutation threshold is required. There is no automatic capability promotion.

Validate locally from the repository root:

```bash
python3 -m unittest scripts/governance/test_verification_evidence.py -v
python3 -m unittest scripts/governance/test_verification_plan.py scripts/governance/test_verification_plan_from_api.py scripts/governance/test_branch_rules_policy.py -v
bash scripts/governance/test-pr-merge-gate.sh
bash scripts/governance/test-doc-drift-check.sh
```

Representative observation exit criteria (before any new merge enforcement): inspect at least one complete R3 record on a trusted-base run, one stale/missing/invalid R3 record producing an inconclusive report, one reviewed escalation/mapping fallback, and one lower-risk record outside the pilot. Compare actual required/job outcomes and scoped evidence with the report; identify false positives/negatives, reviewer burden and fork/bot behavior. The introductory candidate run and local adversarial tests are useful but do not substitute for this observation period. Record evidence in PRs and the [ledger](../capability-ledger.md); separate explicit maintainer approval is required for any selective blocking rollout.
