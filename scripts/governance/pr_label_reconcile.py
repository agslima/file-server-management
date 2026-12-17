#!/usr/bin/env python3
"""Plan safe, idempotent reconciliation of bot-owned pull-request labels.

This module computes API operations only. A separate trusted workflow performs
writes after re-reading the pull request head SHA and current labels.
"""

from __future__ import annotations

import argparse
import json
import os
import re
import stat
import sys
import tempfile
from pathlib import Path
from typing import Any

from pr_label_plan import OWNED_PREFIXES


class ReconciliationError(ValueError):
    """Raised when label state or the classification revision is unsafe."""


REPOSITORY_ROOT = Path(__file__).resolve().parents[2]
FULL_SHA = re.compile(r"\A(?:[0-9a-f]{40}|[0-9a-f]{64})\Z")


def _resolve_json_artifact_path(raw_path: str, label: str) -> Path:
    """Validate and resolve a JSON CLI path within REPOSITORY_ROOT or allowed temp dirs."""
    if not isinstance(raw_path, str) or not raw_path.strip() or "\x00" in raw_path:
        raise ReconciliationError(f"{label} path must be a non-empty string")

    candidate = Path(raw_path)
    if ".." in candidate.parts:
        raise ReconciliationError(f"{label} path must not contain traversal segments")
    if candidate.suffix.lower() != ".json":
        raise ReconciliationError(f"{label} path must end with .json")

    resolved = (
        candidate if candidate.is_absolute() else REPOSITORY_ROOT / candidate
    ).resolve(strict=False)

    allowed_roots = [REPOSITORY_ROOT, Path(tempfile.gettempdir()).resolve()]
    runner_temp = os.environ.get("RUNNER_TEMP", "").strip()
    if runner_temp:
        runner_temp_path = Path(runner_temp)
        if runner_temp_path.is_absolute():
            allowed_roots.append(runner_temp_path.resolve())

    if not any(resolved.is_relative_to(root) for root in allowed_roots):
        raise ReconciliationError(
            f"{label} path must reside inside the repository or temp directory"
        )
    return resolved


def _read_regular_utf8_file(resolved_path: Path, label: str) -> str:
    """Read a regular UTF-8 file with O_NOFOLLOW to prevent symlink escapes."""
    flags = os.O_RDONLY | getattr(os, "O_NOFOLLOW", 0)
    try:
        fd = os.open(resolved_path, flags)
        with os.fdopen(fd, encoding="utf-8") as handle:
            file_stat = os.fstat(handle.fileno())
            if not stat.S_ISREG(file_stat.st_mode):
                raise ReconciliationError(f"{label} path must reference a regular file")
            return handle.read()
    except OSError as error:
        raise ReconciliationError(
            f"unable to read {label} file: {error.strerror or 'I/O error'}"
        ) from error


def _validate_sha(value: Any, field: str) -> str:
    if not isinstance(value, str) or not FULL_SHA.fullmatch(value.lower()):
        raise ReconciliationError(
            f"{field} must be a full 40- or 64-character commit SHA"
        )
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
    additions = sorted(
        label for label in desired_managed if label.lower() not in current_keys
    )
    removals = sorted(
        label for label in current_managed if label.lower() not in desired_keys
    )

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
    parser.add_argument("--plan", required=True, type=str)
    parser.add_argument("--current-labels", required=True, type=str)
    parser.add_argument("--expected-head-sha", required=True)
    parser.add_argument("--observed-head-sha", required=True)
    args = parser.parse_args()

    try:
        plan_path = _resolve_json_artifact_path(args.plan, "plan")
        labels_path = _resolve_json_artifact_path(args.current_labels, "current-labels")
        label_plan = json.loads(_read_regular_utf8_file(plan_path, "plan"))
        current_labels = json.loads(
            _read_regular_utf8_file(labels_path, "current-labels")
        )
        result = build_reconciliation(
            label_plan,
            current_labels,
            args.expected_head_sha,
            args.observed_head_sha,
        )
    except (json.JSONDecodeError, ReconciliationError) as error:
        print(f"PR label reconciliation error: {error}", file=sys.stderr)
        return 2

    sys.stdout.write(json.dumps(result, indent=2, sort_keys=True) + "\n")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
