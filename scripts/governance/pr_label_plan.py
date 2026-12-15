#!/usr/bin/env python3
"""Build deterministic, advisory PR labels from a Stage 6C verification plan."""

from __future__ import annotations

import argparse
import json
import re
import sys
from pathlib import Path
from typing import Any


class LabelPlanError(ValueError):
    """Raised when planner output or PR size metadata is invalid."""


LEVEL_FOR_RISK = {"R0": "L1", "R1": "L2", "R2": "L3", "R3": "L4"}
AREA_IDS = {
    "backend", "file-engine", "frontend", "authz", "storage", "upload",
    "tasks", "audit", "database", "infrastructure", "governance",
    "observability",
}
INVARIANT_IDS = {
    "INV-TENANT", "INV-AUTHZ", "INV-PATH", "INV-LIFECYCLE",
    "INV-MUTATION", "INV-AUDIT",
}
OWNED_PREFIXES = ("area:", "size:", "profile:", "invariant:", "triage:")
SIZE_LABELS = ((10, "XS"), (50, "S"), (200, "M"), (500, "L"))


def _validated_ids(value: Any, allowed: set[str], field: str) -> list[str]:
    if not isinstance(value, list) or any(not isinstance(item, str) for item in value):
        raise LabelPlanError(f"{field} must be a list of strings")
    if len(value) != len(set(value)):
        raise LabelPlanError(f"{field} must not contain duplicates")
    unknown = sorted(set(value) - allowed)
    if unknown:
        raise LabelPlanError(f"{field} contains unknown identifiers: {', '.join(unknown)}")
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


def build_label_plan(plan: dict[str, Any], additions: int, deletions: int) -> dict[str, Any]:
    if not isinstance(plan, dict):
        raise LabelPlanError("verification plan must be a JSON object")
    if plan.get("schema_version") != 1 or plan.get("planner") != "risk-driven-verification":
        raise LabelPlanError("unsupported verification plan schema or planner")
    if plan.get("planner_mode") != "report_only":
        raise LabelPlanError("only report-only verification plans may drive labels")

    risk = plan.get("risk_profile")
    level = plan.get("minimum_gauntlet_level")
    if risk not in LEVEL_FOR_RISK or level != LEVEL_FOR_RISK[risk]:
        raise LabelPlanError("risk profile and Gauntlet level are missing or inconsistent")

    areas = _validated_ids(plan.get("affected_areas"), AREA_IDS, "affected_areas")
    invariants = _validated_ids(
        plan.get("affected_invariants"), INVARIANT_IDS, "affected_invariants"
    )
    unmapped = plan.get("unmapped_paths")
    if not isinstance(unmapped, list) or any(not isinstance(path, str) or not path for path in unmapped):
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
    parser.add_argument("--plan", required=True, type=Path, help="Stage 6C JSON plan")
    parser.add_argument("--additions", required=True, type=int)
    parser.add_argument("--deletions", required=True, type=int)
    args = parser.parse_args()

    try:
        plan = json.loads(args.plan.read_text(encoding="utf-8"))
        result = build_label_plan(plan, args.additions, args.deletions)
    except (OSError, json.JSONDecodeError, LabelPlanError) as error:
        print(f"PR label planner error: {error}", file=sys.stderr)
        return 2

    sys.stdout.write(json.dumps(result, indent=2, sort_keys=True) + "\n")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
