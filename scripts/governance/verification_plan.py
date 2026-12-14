#!/usr/bin/env python3
"""Generate a deterministic, report-only verification plan from a Git diff."""

from __future__ import annotations

import argparse
import fnmatch
import json
import re
import subprocess
import sys
from pathlib import Path, PurePosixPath
from typing import Any


RISK_ORDER = {"R0": 0, "R1": 1, "R2": 2, "R3": 3}
LEVEL_FOR_RISK = {"R0": "L1", "R1": "L2", "R2": "L3", "R3": "L4"}
REPOSITORY_ROOT = Path(__file__).resolve().parents[2]


class PlanError(Exception):
    """Raised when the diff or policy cannot be interpreted safely."""


def run_git_diff(base: str, head: str) -> list[dict[str, str]]:
    for revision in (base, head):
        if not re.fullmatch(r"[0-9a-fA-F]{40}|[0-9a-fA-F]{64}", revision):
            raise PlanError(f"Revision must be a full commit SHA: {revision!r}")
        check = subprocess.run(
            ["git", "rev-parse", "--verify", f"{revision}^{{commit}}"],
            check=False,
            capture_output=True,
            text=True,
            cwd=REPOSITORY_ROOT,
        )
        if check.returncode != 0:
            raise PlanError(f"Git revision is unavailable: {revision}")

    result = subprocess.run(
        ["git", "diff", "--name-status", "-z", "--find-renames", f"{base}...{head}"],
        check=False,
        capture_output=True,
        cwd=REPOSITORY_ROOT,
    )
    if result.returncode != 0:
        detail = result.stderr.decode("utf-8", errors="replace").strip()
        raise PlanError(f"Unable to read Git diff: {detail or 'git diff failed'}")
    return parse_name_status(result.stdout)


def parse_name_status(raw: bytes) -> list[dict[str, str]]:
    """Parse git diff --name-status -z output, including rename/copy pairs."""
    try:
        decoded = raw.decode("utf-8", errors="strict")
    except UnicodeDecodeError as error:
        raise PlanError("Git diff contains a path that is not valid UTF-8") from error
    tokens = decoded.split("\0")
    if tokens and tokens[-1] == "":
        tokens.pop()

    changes: list[dict[str, str]] = []
    index = 0
    while index < len(tokens):
        status = tokens[index]
        index += 1
        if not status:
            raise PlanError("Malformed Git name-status output: empty status token")

        kind = status[0]
        if kind in {"R", "C"}:
            if not re.fullmatch(r"[RC][0-9]{1,3}", status):
                raise PlanError(f"Malformed Git rename/copy status: {status}")
            if index + 1 >= len(tokens):
                raise PlanError(f"Malformed Git name-status output: incomplete {status} record")
            old_path, new_path = tokens[index], tokens[index + 1]
            index += 2
            changes.append({"status": status, "old_path": old_path, "new_path": new_path})
        elif status in {"A", "M", "D", "T"}:
            if index >= len(tokens):
                raise PlanError(f"Malformed Git name-status output: missing path for {status}")
            path = tokens[index]
            index += 1
            changes.append({"status": status, "path": path})
        else:
            raise PlanError(f"Unsupported or malformed Git change status: {status}")

    return changes


def validate_path(path: str) -> str:
    candidate = PurePosixPath(path)
    if not path or candidate.is_absolute() or ".." in candidate.parts:
        raise PlanError(f"Unsafe or malformed repository path in diff: {path!r}")
    return candidate.as_posix()


def load_policy(path: str) -> dict[str, Any]:
    mapping_path = Path(path)
    if not mapping_path.is_absolute():
        mapping_path = REPOSITORY_ROOT / mapping_path
    try:
        with mapping_path.open(encoding="utf-8") as policy_file:
            policy = json.load(policy_file)
    except (OSError, json.JSONDecodeError) as error:
        raise PlanError(f"Unable to load mapping policy {mapping_path}: {error}") from error

    if policy.get("schema_version") != 1:
        raise PlanError("Unsupported change-mapping schema_version")
    profiles = policy.get("risk_profiles")
    rules = policy.get("rules")
    catalog = policy.get("check_catalog")
    fallback = policy.get("fallback")
    if not all(isinstance(item, dict) for item in (profiles, catalog, fallback)) or not isinstance(rules, list):
        raise PlanError("Mapping policy is missing risk_profiles, check_catalog, fallback, or rules")

    invariant_catalog = policy.get("invariant_catalog")
    if not isinstance(invariant_catalog, str) or not invariant_catalog:
        raise PlanError("Mapping policy must identify the canonical invariant catalogue")
    catalog_relative = Path(invariant_catalog)
    if catalog_relative.is_absolute() or ".." in catalog_relative.parts:
        raise PlanError("Invariant catalogue path must remain inside the repository")
    catalog_path = REPOSITORY_ROOT / catalog_relative
    try:
        catalog_text = catalog_path.read_text(encoding="utf-8")
    except OSError as error:
        raise PlanError(f"Unable to read invariant catalogue {catalog_path}: {error}") from error
    known_invariants = set(re.findall(r"\*\*(INV-[A-Z]+)\*\*", catalog_text))
    if not known_invariants:
        raise PlanError("Canonical invariant catalogue contains no recognized invariant IDs")
    fallback_invariants = set(fallback.get("potentially_affected_invariants", []))
    if fallback_invariants != known_invariants:
        raise PlanError(
            "Fallback invariant candidates must match the canonical invariant catalogue; "
            "update change-mapping.json when invariant IDs change"
        )

    previous_level_checks: set[str] = set()
    for risk in ("R0", "R1", "R2", "R3"):
        profile = profiles.get(risk)
        if not isinstance(profile, dict) or profile.get("gauntlet_level") != LEVEL_FOR_RISK[risk]:
            raise PlanError(f"Missing or invalid risk profile or Gauntlet mapping: {risk}")
        level_checks = set(profile.get("additional_check_ids", []))
        if not previous_level_checks.issubset(level_checks):
            raise PlanError(f"Risk profile {risk} drops lower-level Gauntlet requirements")
        validate_check_ids(list(level_checks), catalog, f"profile {risk}")
        previous_level_checks = level_checks

    if fallback.get("risk_profile") not in RISK_ORDER:
        raise PlanError("Fallback contains an unknown risk profile")
    if fallback.get("gauntlet_level") != LEVEL_FOR_RISK[fallback["risk_profile"]]:
        raise PlanError("Fallback Gauntlet level does not match its risk profile")
    validate_check_ids(fallback.get("check_ids", []), catalog, "fallback")

    seen_rule_ids: set[str] = set()
    for rule in rules:
        rule_id = rule.get("id")
        if not isinstance(rule_id, str) or not rule_id or rule_id in seen_rule_ids:
            raise PlanError(f"Missing or duplicate mapping rule ID: {rule_id!r}")
        seen_rule_ids.add(rule_id)
        risk = rule.get("risk_profile")
        if risk not in RISK_ORDER or risk not in profiles:
            raise PlanError(f"Rule {rule_id} has an unknown or undefined risk profile: {risk!r}")
        patterns = rule.get("patterns")
        if not isinstance(patterns, list) or not patterns or not all(isinstance(p, str) and p for p in patterns):
            raise PlanError(f"Rule {rule_id} must define non-empty path patterns")
        invariants = rule.get("invariants", [])
        if not set(invariants).issubset(known_invariants):
            raise PlanError(f"Rule {rule_id} references an unknown invariant ID")
        validate_check_ids(rule.get("check_ids", []), catalog, f"rule {rule_id}")

    return policy


def validate_check_ids(check_ids: Any, catalog: dict[str, Any], owner: str) -> None:
    if not isinstance(check_ids, list):
        raise PlanError(f"Check IDs for {owner} must be a list")
    unknown = sorted(set(check_ids) - set(catalog))
    if unknown:
        raise PlanError(f"{owner} references unknown verification check IDs: {', '.join(unknown)}")


def classify_path(path: str, policy: dict[str, Any]) -> dict[str, Any]:
    normalized = validate_path(path)
    matched = [
        rule for rule in policy["rules"]
        if any(fnmatch.fnmatchcase(normalized, pattern) for pattern in rule["patterns"])
    ]

    explicit_matches = [rule for rule in matched if not rule.get("catch_all", False)]
    if not explicit_matches:
        fallback = policy["fallback"]
        fallback_checks = set(fallback["check_ids"])
        for rule in matched:
            fallback_checks.update(rule.get("check_ids", []))
        return {
            "path": normalized,
            "matched_rule_ids": sorted(rule["id"] for rule in matched),
            "risk_profile": fallback["risk_profile"],
            "gauntlet_level": fallback["gauntlet_level"],
            "invariants": [],
            "check_ids": sorted(fallback_checks),
            "unmapped": True,
        }

    risk = max((rule["risk_profile"] for rule in matched), key=RISK_ORDER.__getitem__)
    check_ids = set(policy["risk_profiles"][risk]["additional_check_ids"])
    invariants: set[str] = set()
    for rule in matched:
        invariants.update(rule.get("invariants", []))
        check_ids.update(rule.get("check_ids", []))

    return {
        "path": normalized,
        "matched_rule_ids": sorted(rule["id"] for rule in matched),
        "risk_profile": risk,
        "gauntlet_level": LEVEL_FOR_RISK[risk],
        "invariants": sorted(invariants),
        "check_ids": sorted(check_ids),
        "unmapped": False,
    }


def build_plan(
    changes: list[dict[str, str]],
    policy: dict[str, Any],
    base: str = "",
    head: str = "",
) -> dict[str, Any]:
    classified_changes: list[dict[str, Any]] = []
    all_paths: list[dict[str, Any]] = []
    unmapped_paths: set[str] = set()
    invariants: set[str] = set()
    check_ids: set[str] = set()
    highest_risk = "R0"

    for change in changes:
        status = change.get("status", "")
        if status.startswith(("R", "C")):
            paths = [change.get("old_path", ""), change.get("new_path", "")]
        else:
            paths = [change.get("path", "")]
        if not all(paths):
            raise PlanError(f"Malformed change record for status {status!r}")

        path_results = [classify_path(path, policy) for path in paths]
        change_risk = max(
            (item["risk_profile"] for item in path_results),
            key=RISK_ORDER.__getitem__,
        )
        for item in path_results:
            all_paths.append({"status": status, **item})
            invariants.update(item["invariants"])
            check_ids.update(item["check_ids"])
            if item["unmapped"]:
                unmapped_paths.add(item["path"])
            if RISK_ORDER[item["risk_profile"]] > RISK_ORDER[highest_risk]:
                highest_risk = item["risk_profile"]

        classified_changes.append({
            "status": status,
            "paths": [item["path"] for item in path_results],
            "risk_profile": change_risk,
            "gauntlet_level": LEVEL_FOR_RISK[change_risk],
        })

    if not changes:
        highest_risk = "R0"

    check_ids.update(policy["risk_profiles"][highest_risk]["additional_check_ids"])
    if unmapped_paths:
        highest_risk = policy["fallback"]["risk_profile"]
        check_ids.update(policy["fallback"]["check_ids"])

    check_catalog = policy["check_catalog"]
    planned_checks = [
        {"id": check_id, **check_catalog[check_id]}
        for check_id in sorted(check_ids)
    ]

    return {
        "schema_version": 1,
        "planner": "risk-driven-verification",
        "planner_mode": "report_only",
        "repository": "agslima/file-server-management",
        "base": base,
        "head": head,
        "change_count": len(changes),
        "path_count": len(all_paths),
        "changes": classified_changes,
        "classified_paths": sorted(all_paths, key=lambda item: (item["path"], item["status"])),
        "risk_profile": highest_risk,
        "minimum_gauntlet_level": LEVEL_FOR_RISK[highest_risk],
        "affected_invariants": sorted(invariants),
        "invariant_assessment": "incomplete" if unmapped_paths else "mapped_paths_only",
        "potentially_affected_invariants": (
            sorted(policy["fallback"]["potentially_affected_invariants"]) if unmapped_paths else []
        ),
        "unmapped_paths": sorted(unmapped_paths),
        "planned_verification": planned_checks,
        "merge_gate_effect": "none",
        "existing_ci_unchanged": True,
        "limitations": [
            "Path mappings are review prompts, not semantic proof of invariant impact.",
            "A planned activity is not evidence that it executed or passed.",
            "Advisory and partial activities remain non-blocking and retain their stated scope.",
            "Unknown paths trigger conservative R3/L4 triage; candidate invariants are not asserted as confirmed impact.",
        ],
    }


def markdown_code(value: str) -> str:
    """Render an untrusted path safely inside a Markdown table code span."""
    escaped = (
        value.replace("`", "ˋ")
        .replace("|", "\\|")
        .replace("\r", "\\r")
        .replace("\n", "\\n")
    )
    return f"`{escaped}`"


def markdown_summary(plan: dict[str, Any]) -> str:
    lines = [
        "# Risk-driven verification plan (report-only)",
        "",
        f"- Base: `{plan['base'] or 'not supplied'}`",
        f"- Head: `{plan['head'] or 'not supplied'}`",
        f"- Changed paths: {plan['path_count']} across {plan['change_count']} change records",
        f"- Recommended profile: **{plan['risk_profile']} / {plan['minimum_gauntlet_level']}**",
        f"- Invariant assessment: **{plan['invariant_assessment']}**",
        f"- Merge-gate effect: **none**",
        "",
        "## Invariant review",
        "",
        f"- Mapped invariants: {', '.join(plan['affected_invariants']) or 'none identified by path mapping'}",
        f"- Unmapped paths: {', '.join(plan['unmapped_paths']) or 'none'}",
    ]
    if plan["potentially_affected_invariants"]:
        lines.extend([
            "- Conservative triage candidates (not confirmed impact): "
            + ", ".join(plan["potentially_affected_invariants"])
        ])

    lines.extend(["", "## Planned verification activities", "", "| Activity | Availability | Source / limitation |", "|---|---|---|"])
    for check in plan["planned_verification"]:
        source = check.get("source", "").replace("|", "\\|").replace("\r", " ").replace("\n", " ")
        lines.append(f"| {check['label']} (`{check['id']}`) | {check['availability']} | {source} |")

    lines.extend([
        "",
        "## Changed paths",
        "",
        "| Status | Path | Risk | Invariants | Mapping rules |",
        "|---|---|---|---|---|",
    ])
    for item in plan["classified_paths"]:
        path = markdown_code(item["path"])
        invs = ", ".join(item["invariants"]) or "—"
        rules = ", ".join(item["matched_rule_ids"]) or "UNMAPPED"
        lines.append(f"| {item['status']} | {path} | {item['risk_profile']} / {item['gauntlet_level']} | {invs} | {rules} |")

    lines.extend([
        "",
        "> This is a planning recommendation, not execution evidence. Existing CI jobs and merge requirements are unchanged. Review the diff and PR context for semantic changes that path mapping cannot infer.",
        "",
    ])
    return "\n".join(lines)


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--base", required=True, help="Base commit SHA/ref")
    parser.add_argument("--head", required=True, help="Head commit SHA/ref")
    parser.add_argument(
        "--mapping",
        default="docs/verification/change-mapping.json",
        help="Path to the machine-readable mapping policy",
    )
    parser.add_argument("--output-json", help="Write the JSON plan to this path; stdout if omitted")
    parser.add_argument("--summary-file", help="Write a Markdown summary to this path")
    args = parser.parse_args()

    try:
        policy = load_policy(args.mapping)
        changes = run_git_diff(args.base, args.head)
        plan = build_plan(changes, policy, args.base, args.head)
    except PlanError as error:
        print(f"verification planner error: {error}", file=sys.stderr)
        return 2

    serialized = json.dumps(plan, indent=2, sort_keys=True) + "\n"
    if args.output_json:
        with open(args.output_json, "w", encoding="utf-8") as output:
            output.write(serialized)
    else:
        sys.stdout.write(serialized)

    if args.summary_file:
        with open(args.summary_file, "w", encoding="utf-8") as output:
            output.write(markdown_summary(plan))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
