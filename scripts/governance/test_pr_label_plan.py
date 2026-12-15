#!/usr/bin/env python3
"""Adversarial tests for deterministic PR label planning."""

from __future__ import annotations

import sys
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts" / "governance"))

from pr_label_plan import LabelPlanError, build_label_plan, size_label  # noqa: E402


def sample_plan(**overrides):
    plan = {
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
    def test_generates_sorted_area_invariant_profile_and_size_labels(self):
        result = build_label_plan(sample_plan(), additions=20, deletions=10)
        self.assertEqual(
            result["labels"],
            [
                "area: backend",
                "area: file-engine",
                "invariant: INV-AUTHZ",
                "invariant: INV-TENANT",
                "profile: R2 / L3",
                "size: S",
            ],
        )
        self.assertTrue(result["advisory"])
        self.assertIn("profile:", result["managed_prefixes"])

    def test_unmapped_paths_add_triage_but_never_label_candidates(self):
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
        self.assertIn("triage: unmapped-paths", result["labels"])
        self.assertNotIn("invariant: INV-AUTHZ", result["labels"])
        self.assertNotIn("invariant: INV-PATH", result["labels"])
        self.assertIn("profile: R3 / L4", result["labels"])

    def test_size_boundaries_match_reference_thresholds(self):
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
                self.assertEqual(size_label(total, 0), label)

    def test_rejects_unknown_area_and_invariant_ids(self):
        with self.assertRaises(LabelPlanError):
            build_label_plan(sample_plan(affected_areas=["unknown"]), 1, 1)
        with self.assertRaises(LabelPlanError):
            build_label_plan(sample_plan(affected_invariants=["INV-UNKNOWN"]), 1, 1)

    def test_rejects_inconsistent_profile_and_level(self):
        with self.assertRaises(LabelPlanError):
            build_label_plan(sample_plan(minimum_gauntlet_level="L2"), 1, 1)

    def test_rejects_non_report_only_or_unknown_planner(self):
        with self.assertRaises(LabelPlanError):
            build_label_plan(sample_plan(planner_mode="enforcing"), 1, 1)
        with self.assertRaises(LabelPlanError):
            build_label_plan(sample_plan(planner="other"), 1, 1)

    def test_rejects_duplicate_ids_and_malformed_unmapped_paths(self):
        with self.assertRaises(LabelPlanError):
            build_label_plan(sample_plan(affected_areas=["backend", "backend"]), 1, 1)
        with self.assertRaises(LabelPlanError):
            build_label_plan(sample_plan(unmapped_paths=[""]), 1, 1)

    def test_rejects_negative_or_boolean_size_inputs(self):
        with self.assertRaises(LabelPlanError):
            size_label(-1, 0)
        with self.assertRaises(LabelPlanError):
            size_label(True, 0)


if __name__ == "__main__":
    unittest.main()
