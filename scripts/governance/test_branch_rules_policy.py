#!/usr/bin/env python3
"""Regression tests for the declarative branch-rules and merge-policy contract."""

from __future__ import annotations

import fnmatch
import json
import re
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


def _verification_policy_patterns(ci_text: str) -> list[str]:
    """Return the glob patterns declared for the `verification_policy` files_yaml group."""
    match = re.search(
        r"^[ \t]*verification_policy:\n((?:[ \t]+- '[^']*'\n?)+)",
        ci_text,
        re.MULTILINE,
    )
    if not match:
        return []
    return re.findall(r"- '([^']*)'", match.group(1))


def _matches_any(path: str, patterns: list[str]) -> bool:
    return any(fnmatch.fnmatchcase(path, pattern) for pattern in patterns)


def _any_changed(changes: dict[str, list[str]], patterns: list[str]) -> bool:
    """tj-actions/changed-files `any_changed` semantics: ACMR (deletions excluded)."""
    return _matches_any_statuses(
        changes, patterns, ("added", "copied", "modified", "renamed")
    )


def _any_modified(changes: dict[str, list[str]], patterns: list[str]) -> bool:
    """tj-actions/changed-files `any_modified` semantics: ACMRD (deletions included)."""
    return _matches_any_statuses(
        changes, patterns, ("added", "copied", "modified", "renamed", "deleted")
    )


def _matches_any_statuses(
    changes: dict[str, list[str]],
    patterns: list[str],
    statuses: tuple[str, ...],
) -> bool:
    return any(
        _matches_any(path, patterns)
        for status in statuses
        for path in changes.get(status, [])
    )


class BranchRulesPolicyTests(unittest.TestCase):
    ruleset: Any
    governance: str
    mapping: str
    ci: str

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
            item
            for item in self.ruleset["rules"]
            if item.get("type") == "required_status_checks"
        ]
        assert len(rules) == 1
        checks = rules[0]["parameters"]["required_status_checks"]
        contexts = [item["context"] for item in checks]
        assert contexts == EXPECTED_CONTEXTS
        assert len(contexts) == len(set(contexts))

        for item in checks:
            expected_integration = 57789 if item["context"] == "CodeQL" else 15368
            assert item["integration_id"] == expected_integration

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
        assert not missing_rules, f"Missing ruleset controls: {missing_rules}"
        pull_request = next(
            item for item in self.ruleset["rules"] if item["type"] == "pull_request"
        )["parameters"]
        assert pull_request["require_code_owner_review"]
        assert pull_request["require_last_push_approval"]
        assert pull_request["required_review_thread_resolution"]
        assert pull_request["allowed_merge_methods"] == ["squash"]

        code_scanning = next(
            item for item in self.ruleset["rules"] if item["type"] == "code_scanning"
        )["parameters"]["code_scanning_tools"]
        assert code_scanning == [
            {
                "tool": "CodeQL",
                "security_alerts_threshold": "high_or_higher",
                "alerts_threshold": "errors",
            }
        ]

    def test_governance_documents_use_the_exact_title_context(self) -> None:
        for context in EXPECTED_CONTEXTS:
            with self.subTest(context=context):
                assert f"`{context}`" in self.governance
                assert f"`{context}`" in self.mapping
        assert "| `title-check` |" not in self.governance
        assert "| `title-check` |" not in self.mapping

    def test_conditional_policy_validation_is_inside_the_aggregate_gate(self) -> None:
        assert (
            "verification_policy: ${{ steps.filter.outputs.verification_policy_any_modified }}"
            in self.ci
        )
        assert (
            "if: ${{ needs.changes.outputs.verification_policy == 'true' }}" in self.ci
        )
        gate = self.ci.split("  pr-merge-gate:", 1)[1].split(
            "  # Advisory planning only.", 1
        )[0]
        assert "- verification-policy-validation" in gate
        assert (
            "VERIFICATION_POLICY_RESULT: ${{ needs['verification-policy-validation'].result }}"
            in gate
        )

        evaluator = (ROOT / "scripts/governance/pr-merge-gate.sh").read_text(
            encoding="utf-8"
        )
        assert (
            'require_if_applicable "Verification Policy Validation" '
            '"$CHANGED_VERIFICATION_POLICY" "${VERIFICATION_POLICY_RESULT:-missing}"'
            in evaluator
        )

    def test_deletion_only_verification_policy_change_triggers_validation(self) -> None:
        """A deletion-only PR touching a verification-policy path must flip the
        verification_policy change output.

        `any_modified` is deletion-aware (ACMRD), so it fires on deletions;
        `any_changed` is not (ACMR), so it stays silent on deletion-only PRs.
        """
        patterns = _verification_policy_patterns(self.ci)
        assert "docs/verification/**" in patterns

        deletion_only = {
            "added": [],
            "copied": [],
            "modified": [],
            "renamed": [],
            "deleted": ["docs/verification/change-mapping.json"],
        }

        assert _any_modified(deletion_only, patterns)
        assert not _any_changed(deletion_only, patterns)

        # Sanity: additions and modifications are detected by both outputs.
        for change in (
            {"modified": ["docs/verification/change-mapping.json"], "deleted": []},
            {"added": ["docs/verification/change-mapping.json"], "deleted": []},
        ):
            full = {
                "added": [],
                "copied": [],
                "modified": [],
                "renamed": [],
                "deleted": [],
                **change,
            }
            assert _any_modified(full, patterns)
            assert _any_changed(full, patterns)

    def test_rename_out_of_policy_paths_triggers_validation(self) -> None:
        """A rename whose old path matches a policy pattern but whose new path
        does not must still flip verification_policy.

        With `output_renamed_files_as_deleted_and_added: true`, the action
        reports the old path as deleted and the new path as added. `any_modified`
        (ACMRD) sees the deleted old path; `any_changed` (ACMR) sees neither a
        matching addition nor a matching modification, so it stays silent.
        """
        patterns = _verification_policy_patterns(self.ci)
        assert "scripts/governance/test_verification_plan*.py" in patterns

        rename_out_of_policy = {
            "added": ["scripts/governance/planner_tests.py"],
            "copied": [],
            "modified": [],
            "renamed": [],
            "deleted": ["scripts/governance/test_verification_plan.py"],
        }

        assert _any_modified(rename_out_of_policy, patterns)
        assert not _any_changed(rename_out_of_policy, patterns)

        # Symmetric case: old path does not match, new path matches → both fire.
        rename_into_policy = {
            "added": ["scripts/governance/test_verification_plan.py"],
            "copied": [],
            "modified": [],
            "renamed": [],
            "deleted": ["scripts/governance/planner_tests.py"],
        }
        assert _any_modified(rename_into_policy, patterns)
        assert _any_changed(rename_into_policy, patterns)


if __name__ == "__main__":
    unittest.main(verbosity=2)
