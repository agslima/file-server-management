#!/usr/bin/env python3
"""Regression tests for the declarative branch-rules and merge-policy contract."""

from __future__ import annotations

import json
import unittest
from pathlib import Path
from typing import Any

ROOT = Path(__file__).resolve().parents[2]
RULESET_PATH = ROOT / ".github" / "rulesets" / "branch-rules.json"

EXPECTED_CONTEXTS = [
    "PR Merge Gate",
    "Validate PR Title",
    "Secret Scan (Gitleaks)",
    "Trivy Gate (Dependencies)",
    "Trivy Gate - Misconfig (IaC)",
    "CodeQL",
    "Analyze (actions)",
    "Analyze (go)",
]


class BranchRulesPolicyTests(unittest.TestCase):
    ruleset: dict[str, Any]
    governance: str
    mapping: str
    ci: str

    @classmethod
    def setUpClass(cls) -> None:
        super().setUpClass()
        cls.ruleset = json.loads(RULESET_PATH.read_text(encoding="utf-8"))
        cls.governance = (ROOT / "docs/governance.md").read_text(encoding="utf-8")
        cls.mapping = (ROOT / "docs/branch-protection-mapping.md").read_text(
            encoding="utf-8"
        )
        cls.ci = (ROOT / ".github/workflows/ci.yml").read_text(encoding="utf-8")

    def test_required_status_contexts_match_the_intended_eight(self) -> None:
        rules = [
            item
            for item in self.ruleset["rules"]
            if item.get("type") == "required_status_checks"
        ]
        self.assertEqual(len(rules), 1)
        checks = rules[0]["parameters"]["required_status_checks"]
        contexts = [item["context"] for item in checks]
        self.assertEqual(contexts, EXPECTED_CONTEXTS)
        self.assertEqual(len(contexts), len(set(contexts)))

        for item in checks:
            expected_integration = 57789 if item["context"] == "CodeQL" else 15368
            self.assertEqual(item["integration_id"], expected_integration)

    def test_other_ruleset_controls_are_preserved(self) -> None:
        rule_types = {item["type"] for item in self.ruleset["rules"]}
        self.assertTrue(
            {
                "deletion",
                "non_fast_forward",
                "code_quality",
                "pull_request",
                "required_linear_history",
                "required_status_checks",
                "code_scanning",
                "update",
                "required_signatures",
            }.issubset(rule_types)
        )
        pull_request = next(
            item for item in self.ruleset["rules"] if item["type"] == "pull_request"
        )["parameters"]
        self.assertTrue(pull_request["require_code_owner_review"])
        self.assertTrue(pull_request["require_last_push_approval"])
        self.assertTrue(pull_request["required_review_thread_resolution"])
        self.assertEqual(pull_request["allowed_merge_methods"], ["squash"])

        code_scanning = next(
            item for item in self.ruleset["rules"] if item["type"] == "code_scanning"
        )["parameters"]["code_scanning_tools"]
        self.assertEqual(
            code_scanning,
            [
                {
                    "tool": "CodeQL",
                    "security_alerts_threshold": "high_or_higher",
                    "alerts_threshold": "errors",
                }
            ],
        )

    def test_governance_documents_use_the_exact_title_context(self) -> None:
        for context in EXPECTED_CONTEXTS:
            with self.subTest(context=context):
                self.assertIn(f"`{context}`", self.governance)
                self.assertIn(f"`{context}`", self.mapping)
        self.assertNotIn("| `title-check` |", self.governance)
        self.assertNotIn("| `title-check` |", self.mapping)

    def test_conditional_policy_validation_is_inside_the_aggregate_gate(self) -> None:
        self.assertIn(
            "verification_policy: ${{ steps.filter.outputs.verification_policy_any_modified }}",
            self.ci,
        )
        self.assertIn(
            "if: ${{ needs.changes.outputs.verification_policy == 'true' }}",
            self.ci,
        )
        gate = self.ci.split("  pr-merge-gate:", 1)[1].split(
            "  # Advisory planning only.", 1
        )[0]
        self.assertIn("- verification-policy-validation", gate)
        self.assertIn(
            "VERIFICATION_POLICY_RESULT: ${{ needs['verification-policy-validation'].result }}",
            gate,
        )

        evaluator = (ROOT / "scripts/governance/pr-merge-gate.sh").read_text(
            encoding="utf-8"
        )
        self.assertIn(
            'require_if_applicable "Verification Policy Validation" '
            '"$CHANGED_VERIFICATION_POLICY" "${VERIFICATION_POLICY_RESULT:-missing}"',
            evaluator,
        )


if __name__ == "__main__":
    unittest.main(verbosity=2)
