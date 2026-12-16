#!/usr/bin/env python3
"""Plan safe, idempotent reconciliation of bot-owned pull-request labels.

This module computes API operations only. A separate trusted workflow performs
writes after re-reading the pull request head SHA and current labels.
"""

from __future__ import annotations

import argparse
import json
import re
import sys
from pathlib import Path
from typing import Any

from pr_label_plan import OWNED_PREFIXES


class ReconciliationError(ValueError):
    """Raised when label state or the classification revision is unsafe."""


FULL_SHA = re.compile(r"\A(?:[0-9a-f]{40}|[0-9a-f]{64})\Z")


def _validate_sha(value: Any, field: str) -> str:
    if not isinstance(value, str) or not FULL_SHA.fullmatch(value.lower()):
        raise ReconciliationError(f"{field} must be a full 40- or 64-character commit SHA")
    return value.lower()


def _validate_labels(labels: Any, field: str) -> list[str]:
    if not isinstance(labels, list) or any(
        not isinstance(label, str) or not label.strip() for label in labels
    ):
        raise ReconciliationError(f"{field} must be a list of non-empty label strings")
    if len(labels) != len(set(labels)):
        raise ReconciliationError(f"{field} must not contain duplicate labels")
    return sorted(labels)


def is_managed_label(label: str) -> bool:
    return any(label.startswith(prefix) for prefix in OWNED_PREFIXES)


def build_reconciliation(
    label_plan: dict[str, Any],
    current_labels: list[str],
    expected_head_sha: str,
    observed_head_sha: str,
) -> dict[str, Any]:
    """Return ordered add/remove operations without touching human-owned labels."""
    if not isinstance(label_plan, dict) or label_plan.get("schema_version") != 1:
        raise ReconciliationError("unsupported label-plan schema")
    if label_plan.get("advisory") is not True:
        raise ReconciliationError("only advisory label plans may be reconciled")

    expected = _validate_sha(expected_head_sha, "expected_head_sha")
    observed = _validate_sha(observed_head_sha, "observed_head_sha")
    source = label_plan.get("source")
    if not isinstance(source, dict):
        raise ReconciliationError("label plan must include source revision metadata")
    planned_head = _validate_sha(source.get("head"), "label_plan.source.head")

    if expected != observed or planned_head != expected:
        raise ReconciliationError(
            "stale classification: expected, observed, and planned head SHAs must match"
        )

    desired = _validate_labels(label_plan.get("labels"), "desired labels")
    current = _validate_labels(current_labels, "current labels")
    invalid_desired = [label for label in desired if not is_managed_label(label)]
    if invalid_desired:
        raise ReconciliationError(
            "label plan contains labels outside bot-owned namespaces: "
            + ", ".join(invalid_desired)
        )

    current_managed = {label for label in current if is_managed_label(label)}
    desired_managed = set(desired)
    current_keys = {label.lower() for label in current_managed}
    desired_keys = {label.lower() for label in desired_managed}
    additions = sorted(label for label in desired_managed if label.lower() not in current_keys)
    removals = sorted(label for label in current_managed if label.lower() not in desired_keys)

    return {
        "schema_version": 1,
        "head_sha": expected,
        "add": additions,
        "remove": removals,
        "preserved_human_labels": sorted(
            label for label in current if not is_managed_label(label)
        ),
        "operation_order": ["add", "remove"],
        "changed": bool(additions or removals),
        "advisory": True,
    }


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--plan", required=True, type=Path)
    parser.add_argument("--current-labels", required=True, type=Path)
    parser.add_argument("--expected-head-sha", required=True)
    parser.add_argument("--observed-head-sha", required=True)
    args = parser.parse_args()

    try:
        label_plan = json.loads(args.plan.read_text(encoding="utf-8"))
        current_labels = json.loads(args.current_labels.read_text(encoding="utf-8"))
        result = build_reconciliation(
            label_plan,
            current_labels,
            args.expected_head_sha,
            args.observed_head_sha,
        )
    except (OSError, json.JSONDecodeError, ReconciliationError) as error:
        print(f"PR label reconciliation error: {error}", file=sys.stderr)
        return 2

    sys.stdout.write(json.dumps(result, indent=2, sort_keys=True) + "\n")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
