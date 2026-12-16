#!/usr/bin/env python3
"""Generate a deterministic, report-only verification plan from a Git diff."""

from __future__ import annotations

import argparse
import fnmatch
import json
import os
import re
import shutil
import stat
import subprocess
import sys
import tempfile
from pathlib import Path, PurePosixPath
from typing import Any

RISK_ORDER = {"R0": 0, "R1": 1, "R2": 2, "R3": 3}
LEVEL_FOR_RISK = {"R0": "L1", "R1": "L2", "R2": "L3", "R3": "L4"}
REPOSITORY_ROOT = Path(__file__).resolve().parents[2]
ALLOWED_POLICY_DIR = REPOSITORY_ROOT / "docs" / "verification"
UNRESOLVED_POLICY_DIR = (
    Path(os.path.normpath(os.path.abspath(__file__))).parents[2]
    / "docs"
    / "verification"
)
CANONICAL_INVARIANT_CATALOG = "docs/verification/invariants.md"
COMMIT_SHA_RE = re.compile(r"\A([0-9a-fA-F]{40}|[0-9a-fA-F]{64})\Z")


def _resolve_git_binary() -> str:
    """Resolve the git executable to an absolute path."""
    git_bin = shutil.which("git")
    if git_bin is None:
        raise PlanError("git executable not found on PATH")
    return git_bin


class PlanError(Exception):
    """Raised when the diff or policy cannot be interpreted safely."""


def _resolve_commit_sha(revision: str) -> str:
    """Validate and resolve a commit SHA to a canonical lowercase hex digest."""
    if not isinstance(revision, str) or "\x00" in revision:
        raise PlanError(f"Revision must be a full commit SHA: {revision!r}")
    match = COMMIT_SHA_RE.fullmatch(revision.strip())
    if not match:
        raise PlanError(f"Revision must be a full commit SHA: {revision!r}")

    candidate_sha = match.group(1).lower()
    # candidate_sha is validated against COMMIT_SHA_RE (hex-only, 40/64 chars) before use
    check = subprocess.run(  # noqa: S603
        [
            _resolve_git_binary(),
            "rev-parse",
            "--verify",
            "--end-of-options",
            f"{candidate_sha}^{{commit}}",
        ],
        check=False,
        capture_output=True,
        text=True,
        cwd=REPOSITORY_ROOT,
    )
    if check.returncode != 0:
        raise PlanError(f"Git revision is unavailable: {candidate_sha}")

    resolved_match = COMMIT_SHA_RE.fullmatch(check.stdout.strip())
    if not resolved_match:
        raise PlanError(
            f"Git resolved an unexpected commit identifier for: {candidate_sha}"
        )
    return resolved_match.group(1).lower()


def run_git_diff(base: str, head: str) -> list[dict[str, str]]:
    base_sha = _resolve_commit_sha(base)
    head_sha = _resolve_commit_sha(head)

    # base_sha and head_sha are validated against COMMIT_SHA_RE before use
    result = subprocess.run(  # noqa: S603
        [
            _resolve_git_binary(),
            "diff",
            "--name-status",
            "-z",
            "--find-renames",
            f"{base_sha}...{head_sha}",
            "--",
        ],
        check=False,
        capture_output=True,
        cwd=REPOSITORY_ROOT,
    )
    if result.returncode != 0:
        detail = result.stderr.decode("utf-8", errors="replace").strip()
        raise PlanError(f"Unable to read Git diff: {detail or 'git diff failed'}")
    return parse_name_status(result.stdout)


def _parse_rename_or_copy(
    status: str, tokens: list[str], index: int
) -> tuple[dict[str, str], int]:
    if not re.fullmatch(r"[RC]\d{1,3}", status):
        raise PlanError(f"Malformed Git rename/copy status: {status}")
    if index + 1 >= len(tokens):
        raise PlanError(f"Malformed Git name-status output: incomplete {status} record")
    record = {
        "status": status,
        "old_path": tokens[index],
        "new_path": tokens[index + 1],
    }
    return record, index + 2


def _parse_single_path_change(
    status: str, tokens: list[str], index: int
) -> tuple[dict[str, str], int]:
    if index >= len(tokens):
        raise PlanError(f"Malformed Git name-status output: missing path for {status}")
    return {"status": status, "path": tokens[index]}, index + 1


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

        if status[0] in {"R", "C"}:
            record, index = _parse_rename_or_copy(status, tokens, index)
        elif status in {"A", "M", "D", "T"}:
            record, index = _parse_single_path_change(status, tokens, index)
        else:
            raise PlanError(f"Unsupported or malformed Git change status: {status}")
        changes.append(record)

    return changes


def validate_path(path: str) -> str:
    candidate = PurePosixPath(path)
    if not path or "\x00" in path or candidate.is_absolute() or ".." in candidate.parts:
        raise PlanError(f"Unsafe or malformed repository path in diff: {path!r}")
    return candidate.as_posix()


def _resolve_repo_path(
    raw_path: str,
    label: str,
    *,
    allowed_suffixes: tuple[str, ...] = (".json", ".md"),
) -> Path:
    """Validate a policy-tree path lexically within ALLOWED_POLICY_DIR."""
    if (
        not isinstance(raw_path, str)
        or not raw_path.strip()
        or "\x00" in raw_path
        or "\\" in raw_path
    ):
        raise PlanError(f"{label} path must be a non-empty string")
    candidate = Path(raw_path)
    if ".." in candidate.parts:
        raise PlanError(f"{label} path must not contain traversal segments")

    normalized = Path(
        os.path.normpath(
            candidate if candidate.is_absolute() else REPOSITORY_ROOT / candidate
        )
    )
    if normalized.is_relative_to(ALLOWED_POLICY_DIR):
        rel_path = normalized.relative_to(ALLOWED_POLICY_DIR)
    elif normalized.is_relative_to(UNRESOLVED_POLICY_DIR):
        rel_path = normalized.relative_to(UNRESOLVED_POLICY_DIR)
    else:
        raise PlanError(f"{label} path must remain inside docs/verification/")

    if not rel_path.parts or rel_path == Path("."):
        raise PlanError(f"{label} path must reference a file")
    if allowed_suffixes and normalized.suffix.lower() not in allowed_suffixes:
        raise PlanError(f"{label} path has an unsupported file extension")
    return ALLOWED_POLICY_DIR / rel_path


def _open_confined_regular_file(resolved_path: Path, label: str) -> int:
    """Open a regular file inside ALLOWED_POLICY_DIR without following symlinks."""
    if not resolved_path.is_relative_to(ALLOWED_POLICY_DIR):
        raise PlanError(f"{label} path must remain inside docs/verification/")
    rel_parts = resolved_path.relative_to(ALLOWED_POLICY_DIR).parts
    if not rel_parts:
        raise PlanError(f"{label} path must reference a file")

    dir_flags = (
        os.O_RDONLY | getattr(os, "O_DIRECTORY", 0) | getattr(os, "O_NOFOLLOW", 0)
    )
    file_flags = os.O_RDONLY | getattr(os, "O_NOFOLLOW", 0)

    current_fd = os.open(ALLOWED_POLICY_DIR, dir_flags)
    try:
        for part in rel_parts[:-1]:
            next_fd = os.open(part, dir_flags, dir_fd=current_fd)
            os.close(current_fd)
            current_fd = next_fd
        return os.open(rel_parts[-1], file_flags, dir_fd=current_fd)
    finally:
        os.close(current_fd)


def _read_regular_utf8_file(resolved_path: Path, label: str) -> str:
    """Read a regular UTF-8 file inside ALLOWED_POLICY_DIR without symlink traversal."""
    try:
        fd = _open_confined_regular_file(resolved_path, label)
        with os.fdopen(fd, encoding="utf-8") as handle:
            file_stat = os.fstat(handle.fileno())
            if not stat.S_ISREG(file_stat.st_mode):
                raise PlanError(f"{label} must reference a regular file")
            return handle.read()
    except OSError as error:
        raise PlanError(f"Unable to read {label}") from error
    except UnicodeDecodeError as error:
        raise PlanError(f"Unable to decode {label} as UTF-8") from error


def _allowed_output_roots() -> tuple[Path, ...]:
    """Return canonical directories permitted for generated plan artifacts."""
    roots = [REPOSITORY_ROOT, Path(tempfile.gettempdir()).resolve()]
    runner_temp = os.environ.get("RUNNER_TEMP", "").strip()
    if runner_temp and "\x00" not in runner_temp:
        runner_temp_path = Path(runner_temp)
        if runner_temp_path.is_absolute() and ".." not in runner_temp_path.parts:
            roots.append(runner_temp_path.resolve())
    return tuple(dict.fromkeys(roots))


def _resolve_output_path(raw_path: str, label: str) -> Path:
    """Resolve an output artifact path within REPOSITORY_ROOT, temp dir, or RUNNER_TEMP."""
    if not isinstance(raw_path, str) or not raw_path.strip() or "\x00" in raw_path:
        raise PlanError(f"{label} path must be a non-empty string")
    candidate = Path(raw_path)
    if ".." in candidate.parts:
        raise PlanError(
            f"{label} path must not contain traversal segments: {raw_path!r}"
        )
    resolved = (
        candidate if candidate.is_absolute() else REPOSITORY_ROOT / candidate
    ).resolve()
    if not any(resolved.is_relative_to(root) for root in _allowed_output_roots()):
        raise PlanError(
            f"{label} path must be inside the repository or temp directory: {raw_path!r}"
        )
    return resolved


def _read_policy_json(path: str) -> dict[str, Any]:
    mapping_path = _resolve_repo_path(
        path, "Mapping policy", allowed_suffixes=(".json",)
    )
    try:
        policy = json.loads(_read_regular_utf8_file(mapping_path, "Mapping policy"))
    except json.JSONDecodeError as error:
        raise PlanError(f"Unable to parse mapping policy JSON: {error}") from error

    if not isinstance(policy, dict) or policy.get("schema_version") != 1:
        raise PlanError("Unsupported change-mapping schema_version")
    return policy


def _load_and_validate_invariants(
    policy: dict[str, Any], fallback: dict[str, Any]
) -> set[str]:
    invariant_catalog = policy.get("invariant_catalog")
    if (
        not isinstance(invariant_catalog, str)
        or invariant_catalog != CANONICAL_INVARIANT_CATALOG
    ):
        raise PlanError(
            "Mapping policy must identify the canonical invariant catalogue"
        )

    catalog_path = _resolve_repo_path(
        CANONICAL_INVARIANT_CATALOG,
        "Invariant catalogue",
        allowed_suffixes=(".md",),
    )
    catalog_text = _read_regular_utf8_file(catalog_path, "Invariant catalogue")

    known_invariants = set(re.findall(r"\*\*(INV-[A-Z]+)\*\*", catalog_text))
    if not known_invariants:
        raise PlanError(
            "Canonical invariant catalogue contains no recognized invariant IDs"
        )

    fallback_invariants = set(fallback.get("potentially_affected_invariants", []))
    if fallback_invariants != known_invariants:
        raise PlanError(
            "Fallback invariant candidates must match the canonical invariant "
            "catalogue; update change-mapping.json when invariant IDs change"
        )
    return known_invariants


def _validate_risk_profiles(profiles: dict[str, Any], catalog: dict[str, Any]) -> None:
    previous_level_checks: set[str] = set()
    for risk in ("R0", "R1", "R2", "R3"):
        profile = profiles.get(risk)
        if (
            not isinstance(profile, dict)
            or profile.get("gauntlet_level") != LEVEL_FOR_RISK[risk]
        ):
            raise PlanError(
                f"Missing or invalid risk profile or Gauntlet mapping: {risk}"
            )
        level_checks = set(profile.get("additional_check_ids", []))
        if not previous_level_checks.issubset(level_checks):
            raise PlanError(
                f"Risk profile {risk} drops lower-level Gauntlet requirements"
            )
        validate_check_ids(list(level_checks), catalog, f"profile {risk}")
        previous_level_checks = level_checks


def _validate_fallback(fallback: dict[str, Any], catalog: dict[str, Any]) -> None:
    if fallback.get("risk_profile") not in RISK_ORDER:
        raise PlanError("Fallback contains an unknown risk profile")
    if fallback.get("gauntlet_level") != LEVEL_FOR_RISK[fallback["risk_profile"]]:
        raise PlanError("Fallback Gauntlet level does not match its risk profile")
    validate_check_ids(fallback.get("check_ids", []), catalog, "fallback")


def _is_str_list(items: Any) -> bool:
    return isinstance(items, list) and all(
        isinstance(item, str) and bool(item) for item in items
    )


def _is_non_empty_str_list(items: Any) -> bool:
    return (
        isinstance(items, list)
        and bool(items)
        and all(isinstance(item, str) and bool(item) for item in items)
    )


def _validate_rule_areas(
    rule: dict[str, Any], rule_id: str, area_catalog: dict[str, Any]
) -> None:
    areas = rule.get("areas", [])
    if not _is_str_list(areas):
        raise PlanError(f"Rule {rule_id} must define a list of non-empty areas")
    if not set(areas).issubset(area_catalog):
        raise PlanError(f"Rule {rule_id} references an unknown area")


def _validate_single_rule(
    rule: Any,
    seen_rule_ids: set[str],
    profiles: dict[str, Any],
    catalog: dict[str, Any],
    area_catalog: dict[str, Any],
    known_invariants: set[str],
) -> None:
    if not isinstance(rule, dict):
        raise PlanError("Mapping rule entry must be an object")

    rule_id = rule.get("id")
    if not isinstance(rule_id, str) or not rule_id or rule_id in seen_rule_ids:
        raise PlanError(f"Missing or duplicate mapping rule ID: {rule_id!r}")
    seen_rule_ids.add(rule_id)

    risk = rule.get("risk_profile")
    if risk not in RISK_ORDER or risk not in profiles:
        raise PlanError(
            f"Rule {rule_id} has an unknown or undefined risk profile: {risk!r}"
        )

    if not _is_non_empty_str_list(rule.get("patterns")):
        raise PlanError(f"Rule {rule_id} must define non-empty path patterns")

    _validate_rule_areas(rule, rule_id, area_catalog)

    invariants = rule.get("invariants", [])
    if not set(invariants).issubset(known_invariants):
        raise PlanError(f"Rule {rule_id} references an unknown invariant ID")
    validate_check_ids(rule.get("check_ids", []), catalog, f"rule {rule_id}")


def _validate_rules(
    rules: list[Any],
    profiles: dict[str, Any],
    catalog: dict[str, Any],
    area_catalog: dict[str, Any],
    known_invariants: set[str],
) -> None:
    seen_rule_ids: set[str] = set()
    for rule in rules:
        _validate_single_rule(
            rule, seen_rule_ids, profiles, catalog, area_catalog, known_invariants
        )


def load_policy(path: str) -> dict[str, Any]:
    policy = _read_policy_json(path)
    profiles = policy.get("risk_profiles")
    rules = policy.get("rules")
    catalog = policy.get("check_catalog")
    area_catalog = policy.get("area_catalog")
    fallback = policy.get("fallback")
    if (
        not isinstance(profiles, dict)
        or not isinstance(catalog, dict)
        or not isinstance(area_catalog, dict)
        or not isinstance(fallback, dict)
        or not isinstance(rules, list)
    ):
        raise PlanError(
            "Mapping policy is missing risk_profiles, check_catalog, fallback, or rules"
        )

    known_invariants = _load_and_validate_invariants(policy, fallback)
    _validate_risk_profiles(profiles, catalog)
    _validate_fallback(fallback, catalog)
    _validate_rules(rules, profiles, catalog, area_catalog, known_invariants)
    return policy


def validate_check_ids(check_ids: Any, catalog: dict[str, Any], owner: str) -> None:
    if not isinstance(check_ids, list):
        raise PlanError(f"Check IDs for {owner} must be a list")
    unknown = sorted(set(check_ids) - set(catalog))
    if unknown:
        raise PlanError(
            f"{owner} references unknown verification check IDs: {', '.join(unknown)}"
        )


def classify_path(path: str, policy: dict[str, Any]) -> dict[str, Any]:
    normalized = validate_path(path)
    matched = [
        rule
        for rule in policy["rules"]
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
            "areas": [],
            "check_ids": sorted(fallback_checks),
            "unmapped": True,
        }

    risk = max((rule["risk_profile"] for rule in matched), key=RISK_ORDER.__getitem__)
    check_ids = set(policy["risk_profiles"][risk]["additional_check_ids"])
    invariants: set[str] = set()
    areas: set[str] = set()
    for rule in matched:
        invariants.update(rule.get("invariants", []))
        areas.update(rule.get("areas", []))
        check_ids.update(rule.get("check_ids", []))

    return {
        "path": normalized,
        "matched_rule_ids": sorted(rule["id"] for rule in matched),
        "risk_profile": risk,
        "gauntlet_level": LEVEL_FOR_RISK[risk],
        "invariants": sorted(invariants),
        "areas": sorted(areas),
        "check_ids": sorted(check_ids),
        "unmapped": False,
    }


def _extract_change_paths(change: dict[str, str], status: str) -> list[str]:
    if status.startswith(("R", "C")):
        paths = [change.get("old_path", ""), change.get("new_path", "")]
    else:
        paths = [change.get("path", "")]
    if not all(paths):
        raise PlanError(f"Malformed change record for status {status!r}")
    return paths


def _classify_change(
    change: dict[str, str],
    policy: dict[str, Any],
) -> tuple[dict[str, Any], list[dict[str, Any]]]:
    status = change.get("status", "")
    paths = _extract_change_paths(change, status)
    path_results = [classify_path(path, policy) for path in paths]
    change_risk = max(
        (item["risk_profile"] for item in path_results),
        key=RISK_ORDER.__getitem__,
    )
    change_summary = {
        "status": status,
        "paths": [item["path"] for item in path_results],
        "risk_profile": change_risk,
        "gauntlet_level": LEVEL_FOR_RISK[change_risk],
    }
    tagged_paths = [{"status": status, **item} for item in path_results]
    return change_summary, tagged_paths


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
    affected_areas: set[str] = set()
    check_ids: set[str] = set()
    highest_risk = "R0"

    for change in changes:
        change_summary, tagged_paths = _classify_change(change, policy)
        classified_changes.append(change_summary)
        for item in tagged_paths:
            all_paths.append(item)
            invariants.update(item["invariants"])
            affected_areas.update(item["areas"])
            check_ids.update(item["check_ids"])
            if item["unmapped"]:
                unmapped_paths.add(item["path"])
            if RISK_ORDER[item["risk_profile"]] > RISK_ORDER[highest_risk]:
                highest_risk = item["risk_profile"]

    check_ids.update(policy["risk_profiles"][highest_risk]["additional_check_ids"])
    if unmapped_paths:
        highest_risk = policy["fallback"]["risk_profile"]
        check_ids.update(policy["fallback"]["check_ids"])

    check_catalog = policy["check_catalog"]
    planned_checks = [
        {"id": check_id, **check_catalog[check_id]} for check_id in sorted(check_ids)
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
        "classified_paths": sorted(
            all_paths, key=lambda item: (item["path"], item["status"])
        ),
        "risk_profile": highest_risk,
        "minimum_gauntlet_level": LEVEL_FOR_RISK[highest_risk],
        "affected_invariants": sorted(invariants),
        "affected_areas": sorted(affected_areas),
        "invariant_assessment": "incomplete" if unmapped_paths else "mapped_paths_only",
        "potentially_affected_invariants": (
            sorted(policy["fallback"]["potentially_affected_invariants"])
            if unmapped_paths
            else []
        ),
        "unmapped_paths": sorted(unmapped_paths),
        "planned_verification": planned_checks,
        "merge_gate_effect": "none",
        "existing_ci_unchanged": True,
        "limitations": [
            "Path mappings are review prompts, not semantic proof of invariant impact.",
            "A planned activity is not evidence that it executed or passed.",
            "Advisory and partial activities remain non-blocking and retain their stated scope.",
            "Unknown paths trigger conservative R3/L4 triage; candidate invariants "
            "are not asserted as confirmed impact.",
        ],
    }


def markdown_code(value: str) -> str:
    """Render an untrusted path safely inside a Markdown table code span."""
    escaped = (
        value.replace("`", "\u02cb")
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
        "- Merge-gate effect: **none**",
        "",
        "## Invariant review",
        "",
        f"- Mapped invariants: {', '.join(plan['affected_invariants']) or 'none identified by path mapping'}",
        f"- Unmapped paths: {', '.join(plan['unmapped_paths']) or 'none'}",
    ]
    if plan["potentially_affected_invariants"]:
        lines.extend(
            [
                "- Conservative triage candidates (not confirmed impact): "
                + ", ".join(plan["potentially_affected_invariants"])
            ]
        )

    lines.extend(
        [
            "",
            "## Planned verification activities",
            "",
            "| Activity | Availability | Source / limitation |",
            "|---|---|---|",
        ]
    )
    for check in plan["planned_verification"]:
        source = (
            check.get("source", "")
            .replace("|", "\\|")
            .replace("\r", " ")
            .replace("\n", " ")
        )
        lines.append(
            f"| {check['label']} (`{check['id']}`) | {check['availability']} | {source} |"
        )

    lines.extend(
        [
            "",
            "## Changed paths",
            "",
            "| Status | Path | Risk | Invariants | Mapping rules |",
            "|---|---|---|---|---|",
        ]
    )
    for item in plan["classified_paths"]:
        path = markdown_code(item["path"])
        invs = ", ".join(item["invariants"]) or "—"
        rules = ", ".join(item["matched_rule_ids"]) or "UNMAPPED"
        lines.append(
            f"| {item['status']} | {path} | {item['risk_profile']} / {item['gauntlet_level']} | {invs} | {rules} |"
        )

    lines.extend(
        [
            "",
            (
                "> This is a planning recommendation, not execution evidence. Existing CI jobs and "
                "merge requirements are unchanged. Review the diff and PR context for semantic "
                "changes that path mapping cannot infer."
            ),
            "",
        ]
    )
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
    parser.add_argument(
        "--output-json", help="Write the JSON plan to this path; stdout if omitted"
    )
    parser.add_argument("--summary-file", help="Write a Markdown summary to this path")
    args = parser.parse_args()

    try:
        output_json_path = (
            _resolve_output_path(args.output_json, "JSON output")
            if args.output_json
            else None
        )
        summary_file_path = (
            _resolve_output_path(args.summary_file, "Summary output")
            if args.summary_file
            else None
        )
        policy = load_policy(args.mapping)
        changes = run_git_diff(args.base, args.head)
        plan = build_plan(changes, policy, args.base, args.head)
    except PlanError as error:
        print(f"verification planner error: {error}", file=sys.stderr)
        return 2

    serialized = json.dumps(plan, indent=2, sort_keys=True) + "\n"
    if output_json_path is not None:
        output_json_path.parent.mkdir(parents=True, exist_ok=True)
        output_json_path.write_text(serialized, encoding="utf-8")
    else:
        sys.stdout.write(serialized)

    if summary_file_path is not None:
        summary_file_path.parent.mkdir(parents=True, exist_ok=True)
        summary_file_path.write_text(markdown_summary(plan), encoding="utf-8")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
