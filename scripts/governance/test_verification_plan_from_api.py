#!/usr/bin/env python3
"""Adversarial tests for the GitHub PR files API adapter."""

from __future__ import annotations

import sys
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts" / "governance"))

import pytest
from verification_plan import PlanError, load_policy
from verification_plan_from_api import MAX_GITHUB_PR_FILES, parse_github_files

POLICY = ROOT / "docs" / "verification" / "change-mapping.json"


class VerificationPlanFromAPITests(unittest.TestCase):
    @classmethod
    def setUpClass(cls) -> None:
        cls.policy = load_policy(str(POLICY))

    def test_maps_all_supported_github_statuses(self):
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

    def test_api_records_reuse_canonical_stage6c_classification(self):
        changes = parse_github_files(
            [
                {
                    "status": "renamed",
                    "filename": "misc/new.go",
                    "previous_filename": "file-engine/internal/authz/old.go",
                }
            ]
        )
        from verification_plan import build_plan

        plan = build_plan(changes, self.policy, "a" * 40, "b" * 40)
        assert plan["risk_profile"] == "R3"
        assert "INV-AUTHZ" in plan["affected_invariants"]
        assert "misc/new.go" in plan["unmapped_paths"]

    def test_rejects_unknown_status_instead_of_under_classifying(self):
        with pytest.raises(PlanError):
            parse_github_files([{"status": "copied", "filename": "copy.go"}])

    def test_rejects_missing_rename_source(self):
        with pytest.raises(PlanError):
            parse_github_files([{"status": "renamed", "filename": "new.go"}])

    def test_rejects_path_traversal(self):
        with pytest.raises(PlanError):
            parse_github_files([{"status": "modified", "filename": "../outside.txt"}])

    def test_rejects_non_array_and_non_object_entries(self):
        with pytest.raises(PlanError):
            parse_github_files({"filename": "file.go"})
        with pytest.raises(PlanError):
            parse_github_files(["not-an-object"])

    def test_rejects_duplicate_file_records(self):
        item = {"status": "modified", "filename": "backend/app/File.php"}
        with pytest.raises(PlanError):
            parse_github_files([item, item])

    def test_fails_closed_at_github_api_3000_file_limit(self):
        payload = [
            {"status": "modified", "filename": f"docs/file-{index}.md"}
            for index in range(MAX_GITHUB_PR_FILES)
        ]
        with pytest.raises(PlanError, match="3000-file API limit"):
            parse_github_files(payload)


if __name__ == "__main__":
    unittest.main(verbosity=2)
