#!/usr/bin/env python3
"""Adversarial tests for safe PR-label reconciliation."""

from __future__ import annotations

import sys
import unittest
from pathlib import Path
from typing import Any

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts" / "governance"))

from pr_label_reconcile import ReconciliationError, build_reconciliation  # noqa: E402

HEAD = "a" * 40
PLAN: dict[str, Any] = {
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
    def test_adds_missing_and_removes_stale_only_in_managed_namespaces(self) -> None:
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
        assert result["add"] == [
            "area: backend",
            "invariant: INV-AUTHZ",
            "profile: R2 / L3",
        ]
        assert result["remove"] == ["area: frontend", "profile: R1 / L2"]
        assert result["preserved_human_labels"] == ["backend", "bug"]
        assert result["operation_order"] == ["add", "remove"]

    def test_unmapped_plan_restores_triage_and_preserves_reviewer_note(self) -> None:
        triage = "triage: unmapped-paths"
        manual = "invariant: INV-LIFECYCLE"
        note = "review: lifecycle"
        plan = {**PLAN, "labels": ["profile: R3 / L4", "size: M", triage]}
        current = ["profile: R3 / L4", "size: M", manual, note]
        result = build_reconciliation(plan, current, HEAD, HEAD)
        assert result["add"] == [triage]
        assert result["remove"] == [manual]
        assert result["preserved_human_labels"] == [note]
        assert not build_reconciliation(plan, [*plan["labels"], note], HEAD, HEAD)[
            "changed"
        ]

    def test_reconciliation_is_idempotent(self) -> None:
        current = ["bug", *PLAN["labels"]]
        result = build_reconciliation(PLAN, current, HEAD, HEAD)
        assert result["add"] == []
        assert result["remove"] == []
        assert not result["changed"]

    def test_human_labels_are_never_removed_even_if_they_look_like_areas(
        self,
    ) -> None:
        current = ["backend", "file-engine", "bug", "security-review"]
        result = build_reconciliation(PLAN, current, HEAD, HEAD)
        assert result["preserved_human_labels"] == [
            "backend",
            "bug",
            "file-engine",
            "security-review",
        ]
        assert "backend" not in result["remove"]

    def test_stale_observed_head_is_rejected(self) -> None:
        with self.assertRaisesRegex(ReconciliationError, "stale classification"):
            build_reconciliation(PLAN, [], HEAD, "c" * 40)

    def test_plan_for_different_head_is_rejected(self) -> None:
        with self.assertRaisesRegex(ReconciliationError, "stale classification"):
            build_reconciliation(PLAN, [], "c" * 40, "c" * 40)

    def test_rejects_short_or_malformed_shas(self) -> None:
        with self.assertRaises(ReconciliationError):
            build_reconciliation(PLAN, [], "not-a-sha", HEAD)

    def test_rejects_non_advisory_or_malformed_plan(self) -> None:
        for bad_plan in ({**PLAN, "advisory": False}, {"schema_version": 2}):
            with (
                self.subTest(plan=bad_plan),
                self.assertRaises(ReconciliationError),
            ):
                build_reconciliation(bad_plan, [], HEAD, HEAD)

    def test_rejects_desired_labels_outside_owned_namespaces(self) -> None:
        bad_plan = {**PLAN, "labels": ["bug"]}
        with self.assertRaisesRegex(ReconciliationError, "outside bot-owned"):
            build_reconciliation(bad_plan, [], HEAD, HEAD)

    def test_rejects_duplicate_or_malformed_current_labels(self) -> None:
        for labels in (["bug", "bug"], [" "]):
            with (
                self.subTest(labels=labels),
                self.assertRaises(ReconciliationError),
            ):
                build_reconciliation(PLAN, labels, HEAD, HEAD)

    def test_unknown_labels_inside_reserved_prefix_are_bot_managed_and_removed(
        self,
    ) -> None:
        result = build_reconciliation(
            PLAN, ["triage: obsolete", "human-note"], HEAD, HEAD
        )
        assert result["remove"] == ["triage: obsolete"]
        assert result["preserved_human_labels"] == ["human-note"]


if __name__ == "__main__":
    unittest.main()
