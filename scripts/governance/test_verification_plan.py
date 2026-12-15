#!/usr/bin/env python3
"""Adversarial tests for the report-only verification planner."""

from __future__ import annotations

import sys
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts" / "governance"))

from verification_plan import (  # noqa: E402
    PlanError,
    build_plan,
    load_policy,
    markdown_summary,
    parse_name_status,
)

POLICY = ROOT / "docs" / "verification" / "change-mapping.json"


class VerificationPlanTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls) -> None:
        cls.policy = load_policy(str(POLICY))

    def test_authz_change_selects_critical_profile_and_invariants(self) -> None:
        plan = build_plan(
            [{"status": "M", "path": "file-engine/internal/authz/policy.go"}],
            self.policy,
        )
        self.assertEqual(plan["risk_profile"], "R3")
        self.assertEqual(plan["minimum_gauntlet_level"], "L4")
        self.assertEqual(plan["affected_invariants"], ["INV-AUTHZ", "INV-TENANT"])
        self.assertIn(
            "critical-authentication-authorization",
            plan["classified_paths"][0]["matched_rule_ids"],
        )
        self.assertIn(
            "file-engine-component", plan["classified_paths"][0]["matched_rule_ids"]
        )
        planned_ids = [item["id"] for item in plan["planned_verification"]]
        self.assertIn("authz-mutation-pilot", planned_ids)
        self.assertIn("adversarial-review", planned_ids)
        self.assertIn("invariant-assurance-argument", planned_ids)

    def test_area_mapping_is_aggregated_deterministically(self) -> None:
        plan = build_plan(
            [
                {"status": "M", "path": "backend/app/Http/Controllers/UploadController.php"},
                {"status": "M", "path": "file-engine/internal/services/upload/complete.go"},
            ],
            self.policy,
        )
        self.assertEqual(
            plan["affected_areas"],
            ["backend", "file-engine", "upload"],
        )
        self.assertEqual(plan["affected_areas"], sorted(set(plan["affected_areas"])))

    def test_unmapped_paths_do_not_invent_affected_areas(self) -> None:
        plan = build_plan(
            [{"status": "M", "path": "unclassified/new-component/file.txt"}],
            self.policy,
        )
        self.assertEqual(plan["affected_areas"], [])
        self.assertEqual(plan["affected_invariants"], [])
        self.assertEqual(plan["risk_profile"], "R3")

    def test_multiple_rules_union_invariants_and_checks(self) -> None:
        plan = build_plan(
            [
                {
                    "status": "M",
                    "path": "file-engine/internal/services/upload/complete.go",
                }
            ],
            self.policy,
        )
        self.assertEqual(plan["risk_profile"], "R2")
        self.assertEqual(
            plan["affected_invariants"],
            ["INV-AUDIT", "INV-LIFECYCLE", "INV-MUTATION"],
        )
        self.assertIn(
            "upload-lifecycle-e2e",
            [item["id"] for item in plan["planned_verification"]],
        )

    def test_highest_risk_wins_across_files(self) -> None:
        plan = build_plan(
            [
                {"status": "M", "path": "docs/setup.md"},
                {"status": "M", "path": "file-engine/internal/app/tasks/processor.go"},
            ],
            self.policy,
        )
        self.assertEqual(plan["risk_profile"], "R2")
        self.assertEqual(plan["minimum_gauntlet_level"], "L3")
        self.assertIn("INV-AUTHZ", plan["affected_invariants"])

    def test_rename_classifies_both_old_and_new_paths(self) -> None:
        plan = build_plan(
            [
                {
                    "status": "R100",
                    "old_path": "file-engine/internal/authz/old.go",
                    "new_path": "misc/renamed.go",
                }
            ],
            self.policy,
        )
        self.assertEqual(plan["risk_profile"], "R3")
        self.assertIn(
            "file-engine/internal/authz/old.go",
            [item["path"] for item in plan["classified_paths"]],
        )
        self.assertIn("misc/renamed.go", plan["unmapped_paths"])
        self.assertEqual(plan["invariant_assessment"], "incomplete")

    def test_deleted_path_retains_its_mapping(self) -> None:
        plan = build_plan(
            [{"status": "D", "path": "file-engine/internal/authz/removed.go"}],
            self.policy,
        )
        self.assertEqual(plan["risk_profile"], "R3")
        self.assertEqual(plan["affected_invariants"], ["INV-AUTHZ", "INV-TENANT"])

    def test_unknown_path_forces_conservative_fallback(self) -> None:
        plan = build_plan(
            [{"status": "M", "path": "new-area/unclassified/source.txt"}],
            self.policy,
        )
        self.assertEqual(plan["risk_profile"], "R3")
        self.assertEqual(plan["minimum_gauntlet_level"], "L4")
        self.assertEqual(plan["affected_invariants"], [])
        self.assertEqual(plan["invariant_assessment"], "incomplete")
        self.assertEqual(
            plan["potentially_affected_invariants"],
            [
                "INV-AUDIT",
                "INV-AUTHZ",
                "INV-LIFECYCLE",
                "INV-MUTATION",
                "INV-PATH",
                "INV-TENANT",
            ],
        )
        self.assertIn(
            "backend-checks", [item["id"] for item in plan["planned_verification"]]
        )
        self.assertIn(
            "security-scan", [item["id"] for item in plan["planned_verification"]]
        )

    def test_unknown_path_cannot_be_downgraded_by_known_low_risk_path(self) -> None:
        plan = build_plan(
            [
                {"status": "M", "path": "docs/setup.md"},
                {"status": "M", "path": "new-area/file.txt"},
            ],
            self.policy,
        )
        self.assertEqual(plan["risk_profile"], "R3")
        self.assertEqual(plan["minimum_gauntlet_level"], "L4")

    def test_storage_adapter_maps_multiple_invariants(self) -> None:
        plan = build_plan(
            [
                {
                    "status": "M",
                    "path": "file-engine/internal/adapters/storage/local/adapter.go",
                }
            ],
            self.policy,
        )
        self.assertEqual(plan["risk_profile"], "R3")
        self.assertEqual(
            plan["affected_invariants"],
            ["INV-AUDIT", "INV-LIFECYCLE", "INV-MUTATION", "INV-PATH", "INV-TENANT"],
        )

    def test_policy_files_are_classified_as_high_risk_governance_changes(self) -> None:
        plan = build_plan(
            [{"status": "M", "path": "docs/verification/change-mapping.json"}],
            self.policy,
        )
        self.assertEqual(plan["risk_profile"], "R2")
        self.assertIn(
            "risk-planner-and-mapping-policy",
            plan["classified_paths"][0]["matched_rule_ids"],
        )

    def test_unknown_package_inside_known_component_still_uses_fallback(self) -> None:
        plan = build_plan(
            [{"status": "M", "path": "file-engine/internal/newsecurity/token.go"}],
            self.policy,
        )
        self.assertEqual(plan["risk_profile"], "R3")
        self.assertEqual(plan["invariant_assessment"], "incomplete")
        self.assertIn(
            "file-engine-component", plan["classified_paths"][0]["matched_rule_ids"]
        )
        self.assertIn(
            "file-engine/internal/newsecurity/token.go", plan["unmapped_paths"]
        )

    def test_known_setup_documentation_uses_explicit_low_risk_mapping(self) -> None:
        plan = build_plan(
            [{"status": "M", "path": "docs/setup.md"}],
            self.policy,
        )
        self.assertEqual(plan["risk_profile"], "R0")
        self.assertEqual(plan["unmapped_paths"], [])

    def test_empty_diff_is_explicit_and_lowest_risk(self) -> None:
        plan = build_plan([], self.policy)
        self.assertEqual(plan["risk_profile"], "R0")
        self.assertEqual(plan["path_count"], 0)
        self.assertEqual(plan["planned_verification"], [])

    def test_name_status_parser_handles_add_delete_rename_and_copy(self) -> None:
        raw = b"A\0new.txt\0D\0old.txt\0R100\0before.go\0after.go\0C090\0source.go\0copy.go\0"
        changes = parse_name_status(raw)
        self.assertEqual(len(changes), 4)
        self.assertEqual(changes[2]["old_path"], "before.go")
        self.assertEqual(changes[2]["new_path"], "after.go")
        self.assertEqual(changes[3]["status"], "C090")

    def test_markdown_summary_escapes_untrusted_path_characters(self) -> None:
        path = "unmapped|path`name\nsecond-line"
        plan = build_plan([{"status": "M", "path": path}], self.policy)
        summary = markdown_summary(plan)
        self.assertIn("unmapped\\|pathˋname\\nsecond-line", summary)

    def test_name_status_parser_rejects_non_utf8_path(self) -> None:
        with self.assertRaises(PlanError):
            parse_name_status(b"M\0\xff\0")

    def test_name_status_parser_rejects_truncated_rename(self) -> None:
        with self.assertRaises(PlanError):
            parse_name_status(b"R100\0only-one-path\0")

    def test_name_status_parser_rejects_malformed_rename_status(self) -> None:
        with self.assertRaises(PlanError):
            parse_name_status(b"R\\0old.go\\0new.go\\0")

    def test_name_status_parser_rejects_unknown_status(self) -> None:
        with self.assertRaises(PlanError):
            parse_name_status(b"Z\0path.txt\0")

    def test_invalid_repository_path_fails_closed(self) -> None:
        with self.assertRaises(PlanError):
            build_plan([{"status": "M", "path": "../outside.txt"}], self.policy)


if __name__ == "__main__":
    unittest.main(verbosity=2)
