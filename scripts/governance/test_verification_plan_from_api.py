#!/usr/bin/env python3
"""Adversarial tests for the GitHub PR files API adapter."""

from __future__ import annotations

import os
import sys
import unittest
from pathlib import Path
from typing import Any
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts" / "governance"))

from verification_plan import PlanError, build_plan, load_policy  # noqa: E402
from verification_plan_from_api import (  # noqa: E402
    MAX_GITHUB_PR_FILES,
    _resolve_artifact_path,
    parse_github_files,
)

POLICY = ROOT / "docs" / "verification" / "change-mapping.json"


class VerificationPlanFromAPITests(unittest.TestCase):
    policy: dict[str, Any]

    @classmethod
    def setUpClass(cls) -> None:
        cls.policy = load_policy(str(POLICY))

    def test_maps_all_supported_github_statuses(self) -> None:
        changes = parse_github_files(
            [
                {"status": "added", "filename": "backend/app/New.php"},
                {"status": "modified", "filename": "docs/setup.md"},
                {"status": "removed", "filename": "backend/app/Old.php"},
                {
                    "status": "renamed",
                    "filename": "file-engine/internal/authz/new.go",
                    "previous_filename": "file-engine/internal/authz/old.go",
                },
            ]
        )
        assert changes == [
            {"status": "A", "path": "backend/app/New.php"},
            {"status": "M", "path": "docs/setup.md"},
            {"status": "D", "path": "backend/app/Old.php"},
            {
                "status": "R100",
                "old_path": "file-engine/internal/authz/old.go",
                "new_path": "file-engine/internal/authz/new.go",
            },
        ]

    def test_api_records_reuse_canonical_stage6c_classification(self) -> None:
        changes = parse_github_files(
            [
                {
                    "status": "renamed",
                    "filename": "misc/new.go",
                    "previous_filename": "file-engine/internal/authz/old.go",
                }
            ]
        )

        plan = build_plan(changes, self.policy, "a" * 40, "b" * 40)
        assert plan["risk_profile"] == "R3"
        assert "INV-AUTHZ" in plan["affected_invariants"]
        assert "misc/new.go" in plan["unmapped_paths"]

    def test_rejects_unknown_status_instead_of_under_classifying(self) -> None:
        with self.assertRaises(PlanError):  # noqa: PT027
            parse_github_files([{"status": "copied", "filename": "copy.go"}])

    def test_rejects_missing_rename_source(self) -> None:
        with self.assertRaises(PlanError):  # noqa: PT027
            parse_github_files([{"status": "renamed", "filename": "new.go"}])

    def test_rejects_path_traversal(self) -> None:
        with self.assertRaises(PlanError):  # noqa: PT027
            parse_github_files([{"status": "modified", "filename": "../outside.txt"}])

    def test_rejects_non_array_and_non_object_entries(self) -> None:
        for payload in ({"filename": "file.go"}, ["not-an-object"]):
            with (
                self.subTest(payload=payload),
                self.assertRaises(PlanError),  # noqa: PT027
            ):
                parse_github_files(payload)

    def test_rejects_duplicate_file_records(self) -> None:
        item = {"status": "modified", "filename": "backend/app/File.php"}
        with self.assertRaises(PlanError):  # noqa: PT027
            parse_github_files([item, item])

    def test_fails_closed_at_github_api_3000_file_limit(self) -> None:
        payload = [
            {"status": "modified", "filename": f"docs/file-{index}.md"}
            for index in range(MAX_GITHUB_PR_FILES)
        ]
        with self.assertRaisesRegex(PlanError, "3000-file API limit"):  # noqa: PT027
            parse_github_files(payload)

    def test_allows_artifact_paths_inside_runner_temp_and_rejects_outside(self) -> None:
        with patch.dict(os.environ, {"RUNNER_TEMP": "/home/runner/work/_temp"}):
            resolved = _resolve_artifact_path(
                "/home/runner/work/_temp/pr-files.json", "GitHub PR files JSON"
            )
            assert resolved == Path("/home/runner/work/_temp/pr-files.json").resolve(
                strict=False
            )
            with self.assertRaisesRegex(
                PlanError, "repository or temp directory"
            ):  # noqa: PT027
                _resolve_artifact_path(
                    "/home/runner/work/outside.json", "GitHub PR files JSON"
                )


if __name__ == "__main__":
    unittest.main(verbosity=2)
