#!/usr/bin/env python3
"""Build a Stage 6C verification plan from GitHub PR files API metadata.

This adapter deliberately consumes filenames/statuses only. It never fetches,
checks out, imports, or executes code from the pull-request head.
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

from verification_plan import PlanError, build_plan, load_policy, validate_path

REPOSITORY_ROOT = Path(__file__).resolve().parents[2]
ALLOWED_POLICY_DIR = (REPOSITORY_ROOT / "docs" / "verification").resolve()
MAX_GITHUB_PR_FILES = 3000
SHA_RE = re.compile(r"\A(?:[0-9a-fA-F]{40}|[0-9a-fA-F]{64})\Z")
STATUS_MAP = {
    "added": "A",
    "modified": "M",
    "removed": "D",
    "renamed": "R100",
}


def _resolve_artifact_path(raw_path: str, label: str) -> Path:
    """Resolve a JSON artifact path inside REPOSITORY_ROOT, temp dir, or RUNNER_TEMP."""
    if not isinstance(raw_path, str) or not raw_path.strip() or "\x00" in raw_path:
        raise PlanError(f"{label} path must be a non-empty string")

    candidate = Path(raw_path)
    if ".." in candidate.parts:
        raise PlanError(f"{label} path must not contain traversal segments")
    if candidate.suffix.lower() != ".json":
        raise PlanError(f"{label} path must end with .json")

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
        raise PlanError(
            f"{label} path must reside inside the repository or temp directory"
        )
    return resolved


def _resolve_policy_arg(raw_path: str) -> str:
    """Validate --mapping before passing to load_policy so CLI taint is sanitized."""
    if not isinstance(raw_path, str) or not raw_path.strip() or "\x00" in raw_path:
        raise PlanError("Mapping policy path must be a non-empty string")

    candidate = Path(raw_path)
    if candidate.is_absolute() or ".." in candidate.parts:
        raise PlanError("Mapping policy path must be a relative path without traversal")
    if candidate.suffix.lower() != ".json":
        raise PlanError("Mapping policy path must end with .json")

    resolved = (REPOSITORY_ROOT / candidate).resolve(strict=False)
    if not resolved.is_relative_to(ALLOWED_POLICY_DIR):
        raise PlanError("Mapping policy path must remain inside docs/verification/")
    return candidate.as_posix()


def _read_regular_utf8_file(resolved_path: Path, label: str) -> str:
    """Read a regular UTF-8 file using O_NOFOLLOW to block symlink escapes."""
    flags = os.O_RDONLY | getattr(os, "O_NOFOLLOW", 0)
    try:
        fd = os.open(resolved_path, flags)
        with os.fdopen(fd, encoding="utf-8") as handle:
            file_stat = os.fstat(handle.fileno())
            if not stat.S_ISREG(file_stat.st_mode):
                raise PlanError(f"{label} must reference a regular file")
            return handle.read()
    except OSError as error:
        raise PlanError(
            f"Unable to read {label}: {error.strerror or 'I/O error'}"
        ) from error


def _write_regular_utf8_file(resolved_path: Path, content: str, label: str) -> None:
    """Write UTF-8 text to a contained path without following symlinks."""
    if resolved_path.is_symlink():
        raise PlanError(f"{label} must not reference a symlink")
    resolved_path.parent.mkdir(parents=True, exist_ok=True)
    flags = os.O_WRONLY | os.O_CREAT | os.O_TRUNC | getattr(os, "O_NOFOLLOW", 0)
    try:
        fd = os.open(resolved_path, flags, 0o644)
        with os.fdopen(fd, "w", encoding="utf-8") as handle:
            handle.write(content)
    except OSError as error:
        raise PlanError(
            f"Unable to write {label}: {error.strerror or 'I/O error'}"
        ) from error


def _parse_github_file_entry(item: Any, index: int) -> dict[str, str]:
    """Validate and normalize a single GitHub PR file entry."""
    if not isinstance(item, dict):
        raise PlanError(f"GitHub PR file entry {index} must be an object")

    api_status = item.get("status")
    if not isinstance(api_status, str):
        raise PlanError(f"GitHub PR file entry {index} has an invalid status")

    status = STATUS_MAP.get(api_status)
    if status is None:
        raise PlanError(
            f"Unsupported GitHub PR file status at entry {index}: {api_status!r}"
        )

    filename = item.get("filename")
    if not isinstance(filename, str):
        raise PlanError(f"GitHub PR file entry {index} has no valid filename")
    normalized_filename = validate_path(filename)

    if status != "R100":
        return {"status": status, "path": normalized_filename}

    previous = item.get("previous_filename")
    if not isinstance(previous, str):
        raise PlanError(
            f"Renamed GitHub PR file entry {index} has no previous_filename"
        )
    return {
        "status": status,
        "old_path": validate_path(previous),
        "new_path": normalized_filename,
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
        record = _parse_github_file_entry(item, index)
        identity = (
            record["status"],
            record.get("old_path", record.get("path", "")),
            record.get("new_path", ""),
        )
        if identity in seen:
            raise PlanError(f"Duplicate GitHub PR file entry at index {index}")
        seen.add(identity)
        changes.append(record)

    return changes


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--base", required=True, help="Trusted PR base commit SHA")
    parser.add_argument(
        "--head", required=True, help="PR head SHA used only as metadata"
    )
    parser.add_argument(
        "--files-json", required=True, help="JSON array returned by pulls.listFiles"
    )
    parser.add_argument(
        "--mapping",
        default="docs/verification/change-mapping.json",
        help="Path to the machine-readable mapping policy",
    )
    parser.add_argument(
        "--output-json", help="Write the JSON plan to this path; stdout if omitted"
    )
    args = parser.parse_args()

    try:
        if not SHA_RE.fullmatch(args.base) or not SHA_RE.fullmatch(args.head):
            raise PlanError(
                "Base and head must be full 40- or 64-character commit SHAs"
            )

        files_path = _resolve_artifact_path(args.files_json, "GitHub PR files JSON")
        mapping_rel_path = _resolve_policy_arg(args.mapping)
        output_path = (
            _resolve_artifact_path(args.output_json, "JSON output")
            if args.output_json
            else None
        )

        payload = json.loads(
            _read_regular_utf8_file(files_path, "GitHub PR files JSON")
        )
        changes = parse_github_files(payload)
        policy = load_policy(mapping_rel_path)
        plan = build_plan(changes, policy, args.base.lower(), args.head.lower())
        serialized = json.dumps(plan, indent=2, sort_keys=True) + "\n"

        if output_path is not None:
            _write_regular_utf8_file(output_path, serialized, "JSON output")
        else:
            sys.stdout.write(serialized)
    except (json.JSONDecodeError, PlanError) as error:
        print(f"API verification planner error: {error}", file=sys.stderr)
        return 2
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
