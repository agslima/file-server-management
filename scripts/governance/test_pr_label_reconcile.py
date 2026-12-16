#!/usr/bin/env python3
"""Adversarial tests for safe PR-label reconciliation."""

from __future__ import annotations

import sys
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts" / "governance"))

from pr_label_reconcile import ReconciliationError, build_reconciliation  # noqa: E402


HEAD = "a" * 40
PLAN = {
    "schema_version": 1,
    "source": {"planner": "risk-driven-verification", "base": "b" * 40, "head": HEAD},
    "labels": [
        "area: backend",
        "invariant: INV-AUTHZ",
        "profile: R2 / L3",
        "size: M",
    ],
    "managed_prefixes": ["area:", "size:", "profile:", "invariant:", "triage:"],
    "advisory": True,
}


class PRLabelReconciliationTests(unittest.TestCase):
    def test_adds_missing_and_removes_stale_only_in_managed_namespaces(self):
        result = build_reconciliation(
            PLAN,
            [
                "bug",
                "backend",
                "area: frontend",
                "profile: R1 / L2",
                "size: M",
            ],
            HEAD,
            HEAD,
        )
        self.assertEqual(
            result["add"],
            ["area: backend", "invariant: INV-AUTHZ", "profile: R2 / L3"],
        )
        self.assertEqual(result["remove"], ["area: frontend", "profile: R1 / L2"])
        self.assertEqual(result["preserved_human_labels"], ["backend", "bug"])
        self.assertEqual(result["operation_order"], ["add", "remove"])

    def test_reconciliation_is_idempotent(self):
        current = ["bug", *PLAN["labels"]]
        result = build_reconciliation(PLAN, current, HEAD, HEAD)
        self.assertEqual(result["add"], [])
        self.assertEqual(result["remove"], [])
        self.assertFalse(result["changed"])

    def test_human_labels_are_never_removed_even_if_they_look_like_areas(self):
        current = ["backend", "file-engine", "bug", "security-review"]
        result = build_reconciliation(PLAN, current, HEAD, HEAD)
        self.assertEqual(
            result["preserved_human_labels"],
            ["backend", "bug", "file-engine", "security-review"],
        )
        self.assertNotIn("backend", result["remove"])

    def test_stale_observed_head_is_rejected(self):
        with self.assertRaisesRegex(ReconciliationError, "stale classification"):
            build_reconciliation(PLAN, [], HEAD, "c" * 40)

    def test_plan_for_different_head_is_rejected(self):
        with self.assertRaisesRegex(ReconciliationError, "stale classification"):
            build_reconciliation(PLAN, [], "c" * 40, "c" * 40)

    def test_rejects_short_or_malformed_shas(self):
        with self.assertRaises(ReconciliationError):
            build_reconciliation(PLAN, [], "not-a-sha", HEAD)

    def test_rejects_non_advisory_or_malformed_plan(self):
        with self.assertRaises(ReconciliationError):
            build_reconciliation({**PLAN, "advisory": False}, [], HEAD, HEAD)
        with self.assertRaises(ReconciliationError):
            build_reconciliation({"schema_version": 2}, [], HEAD, HEAD)

    def test_rejects_desired_labels_outside_owned_namespaces(self):
        with self.assertRaisesRegex(ReconciliationError, "outside bot-owned"):
            build_reconciliation({**PLAN, "labels": ["bug"]}, [], HEAD, HEAD)

    def test_rejects_duplicate_or_malformed_current_labels(self):
        with self.assertRaises(ReconciliationError):
            build_reconciliation(PLAN, ["bug", "bug"], HEAD, HEAD)
        with self.assertRaises(ReconciliationError):
            build_reconciliation(PLAN, [" "], HEAD, HEAD)

    def test_unknown_labels_inside_reserved_prefix_are_bot_managed_and_removed(self):
        result = build_reconciliation(
            PLAN, ["triage: obsolete", "human-note"], HEAD, HEAD
        )
        self.assertEqual(result["remove"], ["triage: obsolete"])
        self.assertEqual(result["preserved_human_labels"], ["human-note"])


if __name__ == "__main__":
    unittest.main()
