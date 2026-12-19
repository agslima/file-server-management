#!/usr/bin/env python3
"""Regression tests for the declarative branch-rules and merge-policy contract."""

from __future__ import annotations

import json
import re
import unittest
from pathlib import Path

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
    @classmethod
    def setUpClass(cls) -> None:
        cls.ruleset = json.loads(RULESET_PATH.read_text(encoding="utf-8"))
        cls.governance = (ROOT / "docs/governance.md").read_text(encoding="utf-8")
        cls.mapping = (ROOT / "docs/branch-protection-mapping.md").read_text(
            encoding="utf-8"
        )
        cls.ci = (ROOT / ".github/workflows/ci.yml").read_text(encoding="utf-8")

    def test_required_status_contexts_match_the_intended_eight(self) -> None:
        rules = [
            item for item in self.ruleset["rules"]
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
        expected_rules = {
            "deletion",
            "non_fast_forward",
            "code_quality",
            "pull_request",
            "required_linear_history",
            "required_status_checks",
            "code_scanning",
            "update",
            "required_signatures",
        }
        missing_rules = expected_rules - rule_types
        self.assertEqual(missing_rules, set(), f"Missing ruleset controls: {missing_rules}")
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

    def test_governance_documents_list_only_the_required_contexts(self) -> None:
        governance = self.governance.replace("\r\n", "\n").split("## Required merge checks\n", 1)[1]
        mapping = self.mapping.replace("\r\n", "\n").split("## Required status checks\n", 1)[1]
        self.assertCountEqual(
            re.findall(r"(?m)^\d+\. `([^`]+)`\s*$", governance.split("\n## ", 1)[0]),
            EXPECTED_CONTEXTS,
        )
        self.assertCountEqual(
            re.findall(r"(?m)^\| `([^`]+)` \|", mapping.split("\n## ", 1)[0]),
            EXPECTED_CONTEXTS,
        )

    def workflow_block(self, text: str, key: str, indent: int) -> str:
        # Inspect the workflow's block style without adding a YAML dependency to CI.
        text = text.replace("\r\n", "\n")
        match = re.search(
            rf"(?m)^ {{{indent}}}{re.escape(key)}:[ \t]*\|?[ \t]*\n"
            rf"((?: {{{indent + 1}}}[^\n]*\n|[ \t]*\n)*)",
            text,
        )
        self.assertIsNotNone(match, f"Missing workflow block: {key}")
        return match[1]

    def test_verification_policy_filter_covers_only_policy_paths(self) -> None:
        changes = self.workflow_block(self.ci, "changes", 2)
        filters = self.workflow_block(changes, "files_yaml", 10)
        paths = self.workflow_block(filters, "verification_policy", 12)
        self.assertCountEqual(
            [item.strip().strip("'\"") for item in re.findall(r"(?m)^ *- (.+)$", paths)],
            [
                "docs/verification/**",
                "docs/governance.md",
                "docs/branch-protection-mapping.md",
                "scripts/governance/verification_plan*.py",
                "scripts/governance/test_verification_plan*.py",
                "scripts/governance/test_branch_rules_policy.py",
                "scripts/governance/pr-merge-gate.sh",
                "scripts/governance/test-pr-merge-gate.sh",
                ".github/rulesets/branch-rules.json",
                ".github/workflows/ci.yml",
                ".github/workflows/ci-pr-validation.yaml",
                ".github/workflows/ci-pr-security-scan.yaml",
                ".github/workflows/codeql.yml",
            ],
        )

    def test_conditional_policy_validation_is_inside_the_aggregate_gate(self) -> None:
        changes = self.workflow_block(self.ci, "changes", 2)
        validation = self.workflow_block(self.ci, "verification-policy-validation", 2)
        gate = self.workflow_block(self.ci, "pr-merge-gate", 2)
        self.assertIn(
            "verification_policy: ${{ steps.filter.outputs.verification_policy_any_changed }}",
            self.workflow_block(changes, "outputs", 4),
        )
        self.assertIn("    needs: changes\n", validation)
        self.assertIn(
            "if: ${{ needs.changes.outputs.verification_policy == 'true' }}",
            validation,
        )
        needs = self.workflow_block(gate, "needs", 4).splitlines()
        self.assertIn("      - verification-policy-validation", needs)
        self.assertNotIn("      - verification-plan", needs)
        env = self.workflow_block(gate, "env", 8)
        self.assertIn(
            "CHANGED_VERIFICATION_POLICY: ${{ needs.changes.outputs.verification_policy }}",
            env,
        )
        self.assertIn(
            "VERIFICATION_POLICY_RESULT: ${{ needs['verification-policy-validation'].result }}",
            env,
        )

    def test_conditional_job_runs_the_policy_checks(self) -> None:
        validation = self.workflow_block(self.ci, "verification-policy-validation", 2)
        steps = self.workflow_block(validation, "steps", 4)
        for command in (
            "python3 -m json.tool docs/verification/change-mapping.json",
            "python3 -m json.tool .github/rulesets/branch-rules.json",
            "python3 -m unittest scripts/governance/test_branch_rules_policy.py",
            "python3 -m unittest scripts/governance/test_verification_plan.py",
            "python3 -m unittest scripts/governance/test_verification_plan_from_api.py",
            "bash scripts/governance/test-pr-merge-gate.sh",
        ):
            with self.subTest(command=command):
                self.assertRegex(steps, rf"(?m)^ +(?:- )?(?:run: )?{re.escape(command)}(?: |$)")


if __name__ == "__main__":
    unittest.main(verbosity=2)
