#!/usr/bin/env python3
"""Report-only Stage 7B assurance completeness; never authorizes a merge."""

from __future__ import annotations

import hashlib
import json
import os
import re
import stat
import sys
from contextlib import ExitStack
from typing import Any

from verification_plan import LEVEL_FOR_RISK, RISK_ORDER

REPOSITORY = "agslima/file-server-management"
JOB_ID = re.compile(
    r"[a-z][a-z0-9_-]*"
)  # Existing FSM subset, not the full Actions grammar.
SHA = re.compile(r"[0-9a-f]{40}")
CL = re.compile(r"^\| `(CL-\d{3})` \|", re.M)
INV = re.compile(r"^## (INV-[A-Z]+)\b", re.M)
BLOCK = re.compile(
    r"^```fsm-assurance[ \t]*\r?\n(.*?)^\x60\x60\x60[ \t]*\r?$", re.M | re.S
)
MARKER = re.compile(r"^```fsm-assurance\b", re.M)
OUTCOMES = {"pass", "fail", "inconclusive", "justified_na"}
JOB_RESULTS = {"success", "failure", "cancelled", "skipped"}
# Scope: a record for selected critical changes, not one campaign per PR.
# False means a justified N/A cannot satisfy this requirement.
REQUIREMENTS = {
    "behavioral_acceptance": True,
    "adversarial_testing": True,
    "adversarial_review": False,
    "invariant_assurance": False,
    "implementation_conformance": True,
    "model_analysis": True,
}
MODEL_JOB = "upload-scan-gate-model"
MAX_BODY = 65536
MAX_TEXT = 4000


class EvidenceError(ValueError):
    """Unusable input: no assurance conclusion is available."""


def require(condition: bool, reason: str) -> None:
    if not condition:
        raise EvidenceError(reason)


def obj(value: Any, label: str) -> dict:
    require(isinstance(value, dict), f"{label} must be an object")
    return value


def keys(value: dict, expected: set[str], label: str) -> None:
    require(set(value) == expected, f"{label} has missing or unknown fields")


def nonblank(value: Any, label: str) -> str:
    require(
        isinstance(value, str)
        and 0 < len(value.strip()) <= MAX_TEXT
        and len(value) <= MAX_TEXT
        and not any(ord(c) < 32 and c not in "\n\t\r" for c in value),
        f"{label} must be bounded nonblank text",
    )
    try:
        value.encode("utf-8")
    except UnicodeError as exc:
        raise EvidenceError(f"{label} must be valid UTF-8") from exc
    return value.strip()


def sha(value: Any, label: str) -> str:
    require(
        isinstance(value, str) and SHA.fullmatch(value) is not None,
        f"{label} must be a full SHA",
    )
    return value


def risk(value: Any, label: str) -> str:
    require(isinstance(value, str) and value in RISK_ORDER, f"{label} must be R0-R3")
    return value


def ids(value: Any, allowed: set[str], label: str) -> list[str]:
    require(
        isinstance(value, list) and all(isinstance(x, str) for x in value),
        f"{label} must be an ID array",
    )
    require(
        len(value) == len(set(value)) and set(value) <= allowed,
        f"{label} has duplicate or unknown IDs",
    )
    return sorted(value)


def strict_json(text: str) -> Any:
    def unique(pairs: list[tuple[str, Any]]) -> dict:
        result = {}
        for key, value in pairs:
            require(key not in result, "duplicate JSON key")
            result[key] = value
        return result

    def invalid_constant(_: str) -> None:
        raise EvidenceError("non-finite JSON value")

    try:
        return json.loads(
            text, object_pairs_hook=unique, parse_constant=invalid_constant
        )
    except (ValueError, RecursionError) as exc:
        if isinstance(exc, EvidenceError):
            raise
        raise EvidenceError("invalid JSON") from exc


def parse_record(body: Any) -> dict:
    require(
        isinstance(body, str) and len(body) <= MAX_BODY, "PR body missing or too large"
    )
    matches = BLOCK.findall(body)
    require(
        len(matches) == 1 and len(MARKER.findall(body)) == 1,
        "exactly one fsm-assurance JSON block required",
    )
    return obj(strict_json(matches[0]), "assurance record")


def validate_context(context: Any) -> dict:
    context = obj(context, "execution context")
    keys(
        context,
        {
            "repository",
            "pr",
            "base",
            "head",
            "tested_merge",
            "run_id",
            "run_attempt",
            "validator_origin",
        },
        "execution context",
    )
    require(context["repository"] == REPOSITORY, "unsupported repository")
    for key in ("base", "head", "tested_merge"):
        sha(context[key], key)
    for key in ("pr", "run_id", "run_attempt"):
        require(
            type(context[key]) is int and context[key] > 0,
            f"{key} must be a positive integer",
        )
    require(
        context["validator_origin"] in ("trusted_base", "candidate_bootstrap"),
        "unknown validator origin",
    )
    return context


def validate_pr(pr: Any, context: dict) -> str:
    pr = obj(pr, "PR metadata")
    require(
        pr.get("repository") == context["repository"]
        and type(pr.get("pr")) is int
        and pr["pr"] == context["pr"]
        and pr.get("base") == context["base"]
        and pr.get("head") == context["head"]
        and pr.get("state") == "open",
        "PR metadata is stale or belongs to a different PR",
    )
    body = pr.get("body")
    require(body is None or isinstance(body, str), "invalid PR body")
    return body or ""


def check_path_consistency(plan: dict, planner_risk: str, invariants: set[str]) -> None:
    """Check classifier output consistency without independently classifying paths."""
    paths, count, changes = (
        plan.get("classified_paths"),
        plan.get("path_count"),
        plan.get("change_count"),
    )
    if not (
        isinstance(paths, list)
        and type(count) is int
        and count == len(paths)
        and type(changes) is int
        and 0 <= changes <= count <= 2 * changes
    ):
        raise EvidenceError("planner path/change count mismatch")
    maximum = "R0"
    mapped: set[str] = set()
    unmapped: set[str] = set()
    for entry in paths:
        entry = obj(entry, "classified path")
        path = entry.get("path")
        if not (
            isinstance(path, str) and bool(path) and type(entry.get("unmapped")) is bool
        ):
            raise EvidenceError("malformed classified path")
        path_risk = risk(entry.get("risk_profile"), "path risk")
        require(
            entry.get("gauntlet_level") == LEVEL_FOR_RISK[path_risk],
            "path risk/level mismatch",
        )
        maximum = max((maximum, path_risk), key=RISK_ORDER.__getitem__)
        mapped.update(ids(entry.get("invariants"), invariants, "path invariant IDs"))
        if entry["unmapped"]:
            unmapped.add(path)
    require(
        maximum == planner_risk
        and mapped == set(plan["affected_invariants"])
        and unmapped == set(plan["unmapped_paths"]),
        "planner classification totals inconsistent",
    )


def validate_plan(plan: Any, context: dict, invariants: set[str]) -> str:
    plan = obj(plan, "planner output")
    require(
        type(plan.get("schema_version")) is int
        and plan["schema_version"] == 1
        and plan.get("planner") == "risk-driven-verification"
        and plan.get("planner_mode") == "report_only"
        and plan.get("merge_gate_effect") == "none"
        and plan.get("repository") == context["repository"]
        and plan.get("base") == context["base"]
        and plan.get("head") == context["head"],
        "planner identity or revision mismatch",
    )
    planner_risk = risk(plan.get("risk_profile"), "planner risk")
    require(
        plan.get("minimum_gauntlet_level") == LEVEL_FOR_RISK[planner_risk],
        "planner risk/level mismatch",
    )
    ids(plan.get("affected_invariants"), invariants, "mapped invariants")
    candidates = ids(
        plan.get("potentially_affected_invariants"), invariants, "candidate invariants"
    )
    unmapped = plan.get("unmapped_paths")
    require(
        isinstance(unmapped, list) and all(isinstance(x, str) and x for x in unmapped),
        "invalid unmapped paths",
    )
    if unmapped:
        require(
            planner_risk == "R3"
            and set(candidates) == invariants
            and plan.get("invariant_assessment") == "incomplete",
            "unmapped paths must retain conservative R3/L4 triage",
        )
    else:
        require(
            not candidates and plan.get("invariant_assessment") == "mapped_paths_only",
            "invalid mapped assessment",
        )
    check_path_consistency(plan, planner_risk, invariants)
    return planner_risk


def observe_jobs(needs: Any) -> dict[str, str]:
    needs = obj(needs, "CI needs")
    results = {}
    for job_id, entry in needs.items():
        require(JOB_ID.fullmatch(job_id) is not None, "invalid job identifier")
        result = obj(entry, "CI job").get("result")
        require(
            isinstance(result, str) and result in JOB_RESULTS, "invalid CI job result"
        )
        results[job_id] = result
    return dict(sorted(results.items()))


def observed_outcome(result: str | None) -> str:
    # "skipped" is an observation, never promoted to a pass by this reporter.
    if result is None:
        return "inconclusive"
    return {"success": "pass", "failure": "fail"}.get(result, "inconclusive")


def validate_review(
    record: dict, context: dict, invariants: set[str], claims: set[str]
) -> dict:
    keys(
        record,
        {
            "schema_version",
            "base",
            "head",
            "reviewed_risk",
            "risk_rationale",
            "invariant_ids",
            "invariant_triage",
            "claim_ids",
            "claim_rationale",
            "review",
            "assurance",
            "evidence",
        },
        "assurance record",
    )
    require(
        type(record["schema_version"]) is int and record["schema_version"] == 1,
        "unknown assurance schema version",
    )
    require(
        record["base"] == context["base"] and record["head"] == context["head"],
        "assurance record revision mismatch",
    )
    reviewer = obj(record["review"], "review")
    keys(reviewer, {"roles", "independent_human", "limitations"}, "review")
    require(
        reviewer["independent_human"] in ("unavailable", "declared_performed"),
        "invalid independent review disclosure",
    )
    return {
        "reviewed_risk": risk(record["reviewed_risk"], "reviewed risk"),
        "risk_rationale": nonblank(record["risk_rationale"], "risk rationale"),
        "invariant_ids": ids(
            record["invariant_ids"], invariants, "reviewed invariant IDs"
        ),
        "invariant_triage": nonblank(record["invariant_triage"], "invariant triage"),
        "claim_ids": ids(record["claim_ids"], claims, "ledger claim IDs"),
        "claim_rationale": nonblank(record["claim_rationale"], "claim rationale"),
        "review": {
            "roles": nonblank(reviewer["roles"], "review roles"),
            "independent_human": reviewer["independent_human"],
            "limitations": nonblank(reviewer["limitations"], "review limitations"),
        },
    }


def assess_requirement(name: str, raw: Any, jobs: dict[str, str]) -> dict:
    row = obj(raw, "evidence requirement")
    keys(row, {"outcome", "reference", "rationale", "ci_job"}, "evidence requirement")
    outcome = row["outcome"]
    require(
        isinstance(outcome, str) and outcome in OUTCOMES, "invalid evidence outcome"
    )
    rationale = nonblank(row["rationale"], "evidence rationale")
    ref = row["reference"]
    require(isinstance(ref, str) and len(ref) <= MAX_TEXT, "invalid evidence reference")
    if outcome == "pass":
        ref = nonblank(ref, "pass evidence reference")
    elif ref.strip():
        ref = nonblank(ref, "evidence reference")
    job = row["ci_job"]
    require(
        job is None or (isinstance(job, str) and JOB_ID.fullmatch(job) is not None),
        "invalid evidence job ID",
    )
    require(job != "pr-merge-gate", "aggregate gate is not scoped assurance evidence")
    require(
        job != MODEL_JOB or name == "model_analysis",
        "model job cannot establish implementation or other assurance",
    )
    require(
        name != "model_analysis" or job in (None, MODEL_JOB),
        "the selected model job is the only same-run model evidence",
    )
    if outcome == "justified_na":
        require(
            REQUIREMENTS[name] and job is None,
            "requirement cannot be waived or cite a job as N/A",
        )
    observed = jobs.get(job) if job else None
    effective = outcome
    if job is not None:
        actual = observed_outcome(observed)
        if actual == "fail":
            effective = "fail"
        elif actual != "pass" and outcome != "fail":
            effective = "inconclusive"
    return {
        "declared_outcome": outcome,
        "reported_outcome": effective,
        "reference": ref,
        "rationale": rationale,
        "ci_job": job,
        "observed_job_result": observed,
        "manual_claim_verified": False,
    }


def build_report(
    plan: Any, pr: Any, context: Any, needs: Any, ledger: str, invariant_catalog: str
) -> dict:
    """An invalid input yields an explicit inconclusive report, never implicit approval."""
    report: dict[str, Any] = {
        "schema_version": 1,
        "mode": "report_only",
        "merge_gate_effect": "none",
        "context": None,
        "planner_risk": None,
        "reviewed_risk": None,
        "effective_risk": "R3",
        "minimum_gauntlet_level": "L4",
        "classification_valid": False,
        "scope": "undetermined",
        "triage": {},
        "review": None,
        "assurance": None,
        "requirements": {},
        "required_evidence": [
            {"id": k, "allows_justified_na": v} for k, v in REQUIREMENTS.items()
        ],
        "observed_ci_jobs": {},
        "aggregate_gate_outcome": "inconclusive",
        "record_body_sha256": None,
        "outcome": "inconclusive",
        "diagnostics": [],
        "limitations": [
            "A pass reports completeness and observed same-run job outcomes, not truth of manual evidence.",
            "No manual declaration authorizes a merge, promotes a capability or establishes independent review.",
            "External evidence references are not fetched; model checks are not implementation proofs.",
            "Same-run job conclusions describe the PR workflow; a change to that workflow can affect their integrity.",
        ],
    }
    try:
        context = validate_context(context)
        report["context"] = context
        jobs = observe_jobs(needs)
        report["observed_ci_jobs"] = jobs
        report["aggregate_gate_outcome"] = observed_outcome(jobs.get("pr-merge-gate"))
        invariants, claims = set(INV.findall(invariant_catalog)), set(
            CL.findall(ledger)
        )
        require(
            bool(invariants) and bool(claims),
            "canonical catalogue or ledger unavailable",
        )
        planned = validate_plan(plan, context, invariants)
        report["planner_risk"] = planned
        report["triage"] = {
            "mapped_invariant_ids": plan["affected_invariants"],
            "candidate_invariant_ids": plan["potentially_affected_invariants"],
            "unmapped_path_count": len(plan["unmapped_paths"]),
        }
        body = validate_pr(pr, context)
        try:
            report["record_body_sha256"] = hashlib.sha256(
                body.encode("utf-8")
            ).hexdigest()
        except UnicodeError as exc:
            raise EvidenceError("PR body is not valid UTF-8") from exc
        record = parse_record(body)
        reviewed = validate_review(record, context, invariants, claims)
        effective = max(
            (planned, reviewed["reviewed_risk"]), key=RISK_ORDER.__getitem__
        )
        report.update(
            reviewed_risk=reviewed["reviewed_risk"],
            effective_risk=effective,
            minimum_gauntlet_level=LEVEL_FOR_RISK[effective],
            classification_valid=True,
            scope="R3/L4" if effective == "R3" else "outside_R3_pilot",
        )
        report["review"] = reviewed
        report["triage"]["reviewed_invariant_ids"] = reviewed["invariant_ids"]
        report["triage"]["planner_floor_retained"] = (
            RISK_ORDER[planned] > RISK_ORDER[reviewed["reviewed_risk"]]
        )
        if effective != "R3":
            # No automatic R1/R2 enforcement; the normal Gauntlet policy still applies.
            report["required_evidence"] = []
            report["outcome"] = "justified_na"
        else:
            assurance = obj(record["assurance"], "assurance argument")
            keys(
                assurance,
                {"claim", "argument", "assumptions", "limitations", "acceptance"},
                "assurance argument",
            )
            report["assurance"] = {
                k: nonblank(v, "assurance " + k) for k, v in assurance.items()
            }
            evidence = obj(record["evidence"], "evidence requirements")
            keys(evidence, set(REQUIREMENTS), "evidence requirements")
            for name in REQUIREMENTS:
                try:
                    report["requirements"][name] = assess_requirement(
                        name, evidence[name], jobs
                    )
                except EvidenceError as exc:
                    report["requirements"][name] = {
                        "reported_outcome": "inconclusive",
                        "manual_claim_verified": False,
                    }
                    report["diagnostics"].append(name + ": " + str(exc))
            outcomes = {v["reported_outcome"] for v in report["requirements"].values()}
            report["outcome"] = (
                "fail"
                if "fail" in outcomes
                else "inconclusive" if "inconclusive" in outcomes else "pass"
            )
    except EvidenceError as exc:
        report["diagnostics"].append(str(exc))

    gate = report["aggregate_gate_outcome"]
    if gate == "fail":
        report["outcome"] = "fail"
    elif gate != "pass" and report["outcome"] != "fail":
        report["outcome"] = "inconclusive"
    return report


def summary(report: dict) -> str:
    # Render only bounded enum/validated identifiers, never PR-supplied Markdown.
    return "\n".join(
        [
            "# Risk-to-evidence report (advisory)",
            "",
            "- Completeness disposition: **" + report["outcome"] + "**",
            "- Planner risk: " + (report["planner_risk"] or "unavailable"),
            "- Reviewed risk: " + (report["reviewed_risk"] or "unavailable"),
            "- Effective risk / minimum level: "
            + report["effective_risk"]
            + " / "
            + report["minimum_gauntlet_level"],
            "- Valid classification: " + str(report["classification_valid"]).lower(),
            "- Aggregate gate observation: " + report["aggregate_gate_outcome"],
            "- Validator origin: "
            + (
                report["context"]["validator_origin"]
                if report["context"]
                else "unavailable"
            ),
            "- Tested merge: "
            + (
                report["context"]["tested_merge"]
                if report["context"]
                else "unavailable"
            ),
            "- Merge-gate effect: none",
            "- Requirement outcomes: "
            + (
                ", ".join(
                    k + "=" + v["reported_outcome"]
                    for k, v in report["requirements"].items()
                )
                or "not evaluated"
            ),
            "- Diagnostics: "
            + str(len(report["diagnostics"]))
            + " (see JSON artifact)",
            "",
            (
                "A completeness pass is not independent acceptance, implementation proof "
                "or verified truth of manual references."
            ),
            "",
        ]
    )


def _read_input(*parts: str) -> str:
    """Read fixed, single-component names beneath the runner's working directory."""
    require(
        bool(parts) and all(p not in ("", ".", "..") and "/" not in p for p in parts),
        "invalid input component",
    )
    with ExitStack() as stack:
        parent = None
        for name in parts[:-1]:
            parent = os.open(
                name, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW, dir_fd=parent
            )
            stack.callback(os.close, parent)
        fd = os.open(
            parts[-1], os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK, dir_fd=parent
        )
        with os.fdopen(fd, encoding="utf-8") as stream:
            info = os.fstat(fd)
            require(
                stat.S_ISREG(info.st_mode) and info.st_nlink == 1,
                "expected private regular input",
            )
            return stream.read()


def main() -> int:
    try:
        require(len(sys.argv) == 1, "unexpected CLI arguments")
        require(
            os.getcwd() == os.environ.get("RUNNER_TEMP") and os.getcwd() != "/",
            "wrong working directory",
        )
        report = build_report(
            strict_json(_read_input("risk-evidence-plan.json")),
            strict_json(_read_input("risk-evidence-pr.json")),
            strict_json(_read_input("risk-evidence-context.json")),
            strict_json(_read_input("risk-evidence-needs.json")),
            _read_input("risk-evidence-base", "docs", "capability-ledger.md"),
            _read_input("risk-evidence-base", "docs", "verification", "invariants.md"),
        )
        payload = (
            json.dumps(report, indent=2, sort_keys=True, ensure_ascii=False) + "\n"
        )
        with open("risk-evidence-report.md", "x", encoding="utf-8") as md:
            md.write(summary(report))
        with open("risk-evidence-report.json", "x", encoding="utf-8") as output:
            output.write(payload)
    except (EvidenceError, OSError, UnicodeError):
        print(
            "risk-to-evidence I/O or invocation invalid; no report can be accepted",
            file=sys.stderr,
        )
        return 2
    return 0  # Completeness disposition lives in the report, never in merge status.


if __name__ == "__main__":
    raise SystemExit(main())
