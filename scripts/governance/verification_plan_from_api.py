#!/usr/bin/env python3
"""Build a Stage 6C verification plan from GitHub PR files API metadata.

This adapter deliberately consumes filenames/statuses only. It never fetches,
checks out, imports, or executes code from the pull-request head.
"""

from __future__ import annotations

import argparse
import json
import re
import sys
from pathlib import Path
from typing import Any

from verification_plan import PlanError, build_plan, load_policy, validate_path

MAX_GITHUB_PR_FILES = 3000
SHA_RE = re.compile(r"\A(?:[0-9a-fA-F]{40}|[0-9a-fA-F]{64})\Z")
STATUS_MAP = {
    "added": "A",
    "modified": "M",
    "removed": "D",
    "renamed": "R100",
}


def parse_github_files(payload: Any) -> list[dict[str, str]]:
    """Validate GitHub's list-pull-request-files response and normalize records."""
    if not isinstance(payload, list):
        raise PlanError("GitHub PR files response must be a JSON array")
    if len(payload) >= MAX_GITHUB_PR_FILES:
        raise PlanError(
            "PR file list reached GitHub's 3000-file API limit; refusing incomplete classification"
        )

    changes: list[dict[str, str]] = []
    seen: set[tuple[str, str, str]] = set()
    for index, item in enumerate(payload):
        if not isinstance(item, dict):
            raise PlanError(f"GitHub PR file entry {index} must be an object")
        api_status = item.get("status")
        if not isinstance(api_status, str):
            raise PlanError(f"GitHub PR file entry {index} has an invalid status")
        status = STATUS_MAP.get(api_status)
        if status is None:
            raise PlanError(f"Unsupported GitHub PR file status at entry {index}: {api_status!r}")

        filename = item.get("filename")
        if not isinstance(filename, str):
            raise PlanError(f"GitHub PR file entry {index} has no valid filename")
        filename = validate_path(filename)

        if status == "R100":
            previous = item.get("previous_filename")
            if not isinstance(previous, str):
                raise PlanError(f"Renamed GitHub PR file entry {index} has no previous_filename")
            previous = validate_path(previous)
            record = {"status": status, "old_path": previous, "new_path": filename}
        else:
            record = {"status": status, "path": filename}

        identity = (status, record.get("old_path", record.get("path", "")), record.get("new_path", ""))
        if identity in seen:
            raise PlanError(f"Duplicate GitHub PR file entry at index {index}")
        seen.add(identity)
        changes.append(record)

    return changes


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--base", required=True, help="Trusted PR base commit SHA")
    parser.add_argument("--head", required=True, help="PR head SHA used only as metadata")
    parser.add_argument("--files-json", required=True, help="JSON array returned by pulls.listFiles")
    parser.add_argument(
        "--mapping",
        default="docs/verification/change-mapping.json",
        help="Path to the machine-readable mapping policy",
    )
    parser.add_argument("--output-json", help="Write the JSON plan to this path; stdout if omitted")
    args = parser.parse_args()

    try:
        if not SHA_RE.fullmatch(args.base) or not SHA_RE.fullmatch(args.head):
            raise PlanError("Base and head must be full 40- or 64-character commit SHAs")
        files_path = Path(args.files_json)
        if not files_path.is_file():
            raise PlanError("GitHub PR files JSON does not exist or is not a regular file")
        payload = json.loads(files_path.read_text(encoding="utf-8"))
        changes = parse_github_files(payload)
        policy = load_policy(args.mapping)
        plan = build_plan(changes, policy, args.base.lower(), args.head.lower())
        serialized = json.dumps(plan, indent=2, sort_keys=True) + "\n"
        if args.output_json:
            output = Path(args.output_json)
            output.parent.mkdir(parents=True, exist_ok=True)
            output.write_text(serialized, encoding="utf-8")
        else:
            sys.stdout.write(serialized)
    except (OSError, json.JSONDecodeError, PlanError) as error:
        print(f"API verification planner error: {error}", file=sys.stderr)
        return 2
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
