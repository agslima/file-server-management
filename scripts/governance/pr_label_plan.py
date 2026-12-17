#!/usr/bin/env python3
"""Build deterministic, advisory PR labels from a Stage 6C verification plan."""

from __future__ import annotations

import argparse
import json
import os
import stat
import sys
import tempfile
from pathlib import Path
from typing import Any


class LabelPlanError(ValueError):
    """Raised when planner output or PR size metadata is invalid."""


REPOSITORY_ROOT = Path(__file__).resolve().parents[2]
LEVEL_FOR_RISK = {"R0": "L1", "R1": "L2", "R2": "L3", "R3": "L4"}
AREA_IDS = {
    "backend",
    "file-engine",
    "frontend",
    "authz",
    "storage",
    "upload",
    "tasks",
    "audit",
    "database",
    "infrastructure",
    "governance",
    "observability",
}
INVARIANT_IDS = {
    "INV-TENANT",
    "INV-AUTHZ",
    "INV-PATH",
    "INV-LIFECYCLE",
    "INV-MUTATION",
    "INV-AUDIT",
}
OWNED_PREFIXES = ("area:", "size:", "profile:", "invariant:", "triage:")
SIZE_LABELS = ((10, "XS"), (50, "S"), (200, "M"), (500, "L"))


def _resolve_plan_path(raw_path: str) -> Path:
    """Validate and resolve --plan within REPOSITORY_ROOT, temp dir, or RUNNER_TEMP."""
    if not isinstance(raw_path, str) or not raw_path.strip() or "\x00" in raw_path:
        raise LabelPlanError("plan path must be a non-empty string")

    candidate = Path(raw_path)
    if ".." in candidate.parts:
        raise LabelPlanError("plan path must not contain traversal segments")
    if candidate.suffix.lower() != ".json":
        raise LabelPlanError("plan path must end with .json")

    resolved = (
        candidate if candidate.is_absolute() else REPOSITORY_ROOT / candidate
    ).resolve(strict=False)
    allowed_roots = [REPOSITORY_ROOT, Path(tempfile.gettempdir()).resolve()]
    runner_temp = os.environ.get("RUNNER_TEMP", "").strip()
    if runner_temp and "\x00" not in runner_temp:
        runner_temp_path = Path(runner_temp)
        if (
            runner_temp_path.is_absolute()
            and ".." not in runner_temp_path.parts
            and len(runner_temp_path.parts) > 1
        ):
            allowed_roots.append(runner_temp_path.resolve(strict=False))

    if not any(resolved.is_relative_to(root) for root in allowed_roots):
        raise LabelPlanError(
            "plan path must reside inside the repository or temp directory"
        )
    return resolved


def _read_regular_utf8_file(resolved_path: Path) -> str:
    """Read a regular UTF-8 file with O_NOFOLLOW to prevent symlink escapes."""
    flags = os.O_RDONLY | getattr(os, "O_NOFOLLOW", 0)
    try:
        fd = os.open(resolved_path, flags)
        with os.fdopen(fd, encoding="utf-8") as handle:
            file_stat = os.fstat(handle.fileno())
            if not stat.S_ISREG(file_stat.st_mode):
                raise LabelPlanError("plan path must reference a regular file")
            return handle.read()
    except OSError as error:
        raise LabelPlanError(
            f"unable to read plan file: {error.strerror or 'I/O error'}"
        ) from error


def _validated_ids(value: Any, allowed: set[str], field: str) -> list[str]:
    if not isinstance(value, list) or any(not isinstance(item, str) for item in value):
        raise LabelPlanError(f"{field} must be a list of strings")
    if len(value) != len(set(value)):
        raise LabelPlanError(f"{field} must not contain duplicates")
    unknown = sorted(set(value) - allowed)
    if unknown:
        raise LabelPlanError(
            f"{field} contains unknown identifiers: {', '.join(unknown)}"
        )
    return sorted(value)


def size_label(additions: int, deletions: int) -> str:
    for name, value in (("additions", additions), ("deletions", deletions)):
        if isinstance(value, bool) or not isinstance(value, int) or value < 0:
            raise LabelPlanError(f"{name} must be a non-negative integer")
    changed_lines = additions + deletions
    for threshold, label in SIZE_LABELS:
        if changed_lines < threshold:
            return f"size: {label}"
    return "size: XL"


def build_label_plan(
    plan: dict[str, Any], additions: int, deletions: int
) -> dict[str, Any]:
    if not isinstance(plan, dict):
        raise LabelPlanError("verification plan must be a JSON object")
    if (
        plan.get("schema_version") != 1
        or plan.get("planner") != "risk-driven-verification"
    ):
        raise LabelPlanError("unsupported verification plan schema or planner")
    if plan.get("planner_mode") != "report_only":
        raise LabelPlanError("only report-only verification plans may drive labels")

    risk = plan.get("risk_profile")
    level = plan.get("minimum_gauntlet_level")
    if risk not in LEVEL_FOR_RISK or level != LEVEL_FOR_RISK[risk]:
        raise LabelPlanError(
            "risk profile and Gauntlet level are missing or inconsistent"
        )

    areas = _validated_ids(plan.get("affected_areas"), AREA_IDS, "affected_areas")
    invariants = _validated_ids(
        plan.get("affected_invariants"), INVARIANT_IDS, "affected_invariants"
    )
    unmapped = plan.get("unmapped_paths")
    if not isinstance(unmapped, list) or any(
        not isinstance(path, str) or not path for path in unmapped
    ):
        raise LabelPlanError("unmapped_paths must be a list of non-empty strings")

    labels = {f"area: {area}" for area in areas}
    labels.update(f"invariant: {invariant}" for invariant in invariants)
    labels.add(f"profile: {risk} / {level}")
    labels.add(size_label(additions, deletions))
    if unmapped:
        labels.add("triage: unmapped-paths")

    return {
        "schema_version": 1,
        "source": {
            "planner": "risk-driven-verification",
            "base": plan.get("base", ""),
            "head": plan.get("head", ""),
        },
        "labels": sorted(labels),
        "managed_prefixes": list(OWNED_PREFIXES),
        "advisory": True,
    }


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--plan", required=True, type=str, help="Stage 6C JSON plan")
    parser.add_argument("--additions", required=True, type=int)
    parser.add_argument("--deletions", required=True, type=int)
    args = parser.parse_args()

    try:
        plan_path = _resolve_plan_path(args.plan)
        plan = json.loads(_read_regular_utf8_file(plan_path))
        result = build_label_plan(plan, args.additions, args.deletions)
    except (json.JSONDecodeError, LabelPlanError) as error:
        print(f"PR label planner error: {error}", file=sys.stderr)
        return 2

    sys.stdout.write(json.dumps(result, indent=2, sort_keys=True) + "\n")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
