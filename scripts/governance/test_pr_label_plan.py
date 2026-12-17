#!/usr/bin/env python3
"""Adversarial tests for deterministic PR label planning."""

from __future__ import annotations

import os
import sys
import unittest
from pathlib import Path
from typing import Any
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts" / "governance"))

from pr_label_plan import (  # noqa: E402
    LabelPlanError,
    _resolve_plan_path,
    build_label_plan,
    size_label,
)


def sample_plan(**overrides: Any) -> dict[str, Any]:
    plan: dict[str, Any] = {
        "schema_version": 1,
        "planner": "risk-driven-verification",
        "planner_mode": "report_only",
        "base": "base-sha",
        "head": "head-sha",
        "risk_profile": "R2",
        "minimum_gauntlet_level": "L3",
        "affected_areas": ["backend", "file-engine"],
        "affected_invariants": ["INV-AUTHZ", "INV-TENANT"],
        "unmapped_paths": [],
        "potentially_affected_invariants": [],
    }
    plan.update(overrides)
    return plan


class PRLabelPlanTests(unittest.TestCase):
    def test_generates_sorted_area_invariant_profile_and_size_labels(self) -> None:
        result = build_label_plan(sample_plan(), additions=20, deletions=10)
        assert result["labels"] == [
            "area: backend",
            "area: file-engine",
            "invariant: INV-AUTHZ",
            "invariant: INV-TENANT",
            "profile: R2 / L3",
            "size: S",
        ]
        assert result["advisory"]
        assert "profile:" in result["managed_prefixes"]

    def test_unmapped_paths_add_triage_but_never_label_candidates(self) -> None:
        result = build_label_plan(
            sample_plan(
                risk_profile="R3",
                minimum_gauntlet_level="L4",
                affected_areas=[],
                affected_invariants=[],
                unmapped_paths=["new-component/file.go"],
                potentially_affected_invariants=["INV-AUTHZ", "INV-PATH"],
            ),
            additions=0,
            deletions=0,
        )
        assert "triage: unmapped-paths" in result["labels"]
        assert "invariant: INV-AUTHZ" not in result["labels"]
        assert "invariant: INV-PATH" not in result["labels"]
        assert "profile: R3 / L4" in result["labels"]

    def test_size_boundaries_match_reference_thresholds(self) -> None:
        expected = {
            0: "size: XS",
            9: "size: XS",
            10: "size: S",
            49: "size: S",
            50: "size: M",
            199: "size: M",
            200: "size: L",
            499: "size: L",
            500: "size: XL",
        }
        for total, label in expected.items():
            with self.subTest(total=total):
                assert size_label(total, 0) == label

    def test_rejects_unknown_area_and_invariant_ids(self) -> None:
        for plan in (
            sample_plan(affected_areas=["unknown"]),
            sample_plan(affected_invariants=["INV-UNKNOWN"]),
        ):
            with (
                self.subTest(plan=plan),
                self.assertRaises(LabelPlanError),  # noqa: PT027
            ):
                build_label_plan(plan, 1, 1)

    def test_rejects_inconsistent_profile_and_level(self) -> None:
        plan = sample_plan(minimum_gauntlet_level="L2")
        with self.assertRaises(LabelPlanError):  # noqa: PT027
            build_label_plan(plan, 1, 1)

    def test_rejects_non_report_only_or_unknown_planner(self) -> None:
        for plan in (
            sample_plan(planner_mode="enforcing"),
            sample_plan(planner="other"),
        ):
            with (
                self.subTest(plan=plan),
                self.assertRaises(LabelPlanError),  # noqa: PT027
            ):
                build_label_plan(plan, 1, 1)

    def test_rejects_duplicate_ids_and_malformed_unmapped_paths(self) -> None:
        for plan in (
            sample_plan(affected_areas=["backend", "backend"]),
            sample_plan(unmapped_paths=[""]),
        ):
            with (
                self.subTest(plan=plan),
                self.assertRaises(LabelPlanError),  # noqa: PT027
            ):
                build_label_plan(plan, 1, 1)

    def test_rejects_negative_or_boolean_size_inputs(self) -> None:
        for additions in (-1, True):
            with (
                self.subTest(additions=additions),
                self.assertRaises(LabelPlanError),  # noqa: PT027
            ):
                size_label(additions, 0)

    def test_allows_plan_paths_inside_runner_temp_and_rejects_outside(self) -> None:
        with patch.dict(os.environ, {"RUNNER_TEMP": "/home/runner/work/_temp"}):
            resolved = _resolve_plan_path(
                "/home/runner/work/_temp/verification-plan.json"
            )
            assert resolved == Path(
                "/home/runner/work/_temp/verification-plan.json"
            ).resolve(strict=False)
            with self.assertRaisesRegex(  # noqa: PT027
                LabelPlanError, "repository or temp directory"
            ):
                _resolve_plan_path("/home/runner/work/outside.json")


if __name__ == "__main__":
    unittest.main()
