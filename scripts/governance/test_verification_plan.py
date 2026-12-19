#!/usr/bin/env python3
"""Adversarial tests for the report-only verification planner."""

from __future__ import annotations

import json
import re
import sys
import tempfile
import unittest
from pathlib import Path
from typing import Any
from unittest import mock

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts" / "governance"))

import verification_plan  # noqa: E402
from verification_plan import (  # noqa: E402
    PlanError,
    _resolve_repo_path,
    build_plan,
    load_policy,
    markdown_summary,
    parse_name_status,
)

POLICY = ROOT / "docs" / "verification" / "change-mapping.json"
WORKFLOWS = ROOT / ".github" / "workflows"
MODEL_ACTIVITY = "upload-scan-gate-model"
MODEL_WORKFLOW = f"{MODEL_ACTIVITY}.yml"


def yaml_block(document: str, key: str, indent: int) -> str:
    """Read a known workflow key and its indented body without a YAML dependency."""
    match = re.search(rf"^ {{{indent}}}{re.escape(key)}:", document, re.MULTILINE)
    assert match is not None, f"Missing workflow key: {key}"
    header, *body = document[match.start():].splitlines()
    block = [header]
    for line in body:
        if line.strip() and not line.startswith(" " * (indent + 1)):
            break
        block.append(line)
    return "\n".join(block)


class VerificationPlanTests(unittest.TestCase):
    policy: dict[str, Any]

    @classmethod
    def setUpClass(cls) -> None:
        cls.policy = load_policy(str(POLICY))

    def test_authz_change_selects_critical_profile_and_invariants(self) -> None:
        plan = build_plan(
            [{"status": "M", "path": "file-engine/internal/authz/policy.go"}],
            self.policy,
        )
        assert plan["risk_profile"] == "R3"
        assert plan["minimum_gauntlet_level"] == "L4"
        assert plan["affected_invariants"] == ["INV-AUTHZ", "INV-TENANT"]
        assert (
            "critical-authentication-authorization"
            in plan["classified_paths"][0]["matched_rule_ids"]
        )
        assert (
            "file-engine-component" in plan["classified_paths"][0]["matched_rule_ids"]
        )
        planned_ids = [item["id"] for item in plan["planned_verification"]]
        assert "authz-mutation-pilot" in planned_ids
        assert "adversarial-review" in planned_ids
        assert "invariant-assurance-argument" in planned_ids

    def test_area_mapping_is_aggregated_deterministically(self) -> None:
        plan = build_plan(
            [
                {
                    "status": "M",
                    "path": "backend/app/Http/Controllers/UploadController.php",
                },
                {
                    "status": "M",
                    "path": "file-engine/internal/services/upload/complete.go",
                },
            ],
            self.policy,
        )
        assert plan["affected_areas"] == ["backend", "file-engine", "upload"]
        assert plan["affected_areas"] == sorted(set(plan["affected_areas"]))

    def test_unmapped_paths_do_not_invent_affected_areas(self) -> None:
        plan = build_plan(
            [{"status": "M", "path": "unclassified/new-component/file.txt"}],
            self.policy,
        )
        assert plan["affected_areas"] == []
        assert plan["affected_invariants"] == []
        assert plan["risk_profile"] == "R3"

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
        assert plan["risk_profile"] == "R2"
        assert plan["affected_invariants"] == [
            "INV-AUDIT",
            "INV-LIFECYCLE",
            "INV-MUTATION",
        ]
        assert "upload-lifecycle-e2e" in [
            item["id"] for item in plan["planned_verification"]
        ]

    def test_highest_risk_wins_across_files(self) -> None:
        plan = build_plan(
            [
                {"status": "M", "path": "docs/setup.md"},
                {"status": "M", "path": "file-engine/internal/app/tasks/processor.go"},
            ],
            self.policy,
        )
        assert plan["risk_profile"] == "R2"
        assert plan["minimum_gauntlet_level"] == "L3"
        assert "INV-AUTHZ" in plan["affected_invariants"]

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
        assert plan["risk_profile"] == "R3"
        assert "file-engine/internal/authz/old.go" in [
            item["path"] for item in plan["classified_paths"]
        ]
        assert "misc/renamed.go" in plan["unmapped_paths"]
        assert plan["invariant_assessment"] == "incomplete"

    def test_deleted_path_retains_its_mapping(self) -> None:
        plan = build_plan(
            [{"status": "D", "path": "file-engine/internal/authz/removed.go"}],
            self.policy,
        )
        assert plan["risk_profile"] == "R3"
        assert plan["affected_invariants"] == ["INV-AUTHZ", "INV-TENANT"]

    def test_unknown_path_forces_conservative_fallback(self) -> None:
        plan = build_plan(
            [{"status": "M", "path": "new-area/unclassified/source.txt"}],
            self.policy,
        )
        assert plan["risk_profile"] == "R3"
        assert plan["minimum_gauntlet_level"] == "L4"
        assert plan["affected_invariants"] == []
        assert plan["invariant_assessment"] == "incomplete"
        assert plan["potentially_affected_invariants"] == [
            "INV-AUDIT",
            "INV-AUTHZ",
            "INV-LIFECYCLE",
            "INV-MUTATION",
            "INV-PATH",
            "INV-TENANT",
        ]
        assert "backend-checks" in [item["id"] for item in plan["planned_verification"]]
        assert "security-scan" in [item["id"] for item in plan["planned_verification"]]

    def test_unknown_path_cannot_be_downgraded_by_known_low_risk_path(self) -> None:
        plan = build_plan(
            [
                {"status": "M", "path": "docs/setup.md"},
                {"status": "M", "path": "new-area/file.txt"},
            ],
            self.policy,
        )
        assert plan["risk_profile"] == "R3"
        assert plan["minimum_gauntlet_level"] == "L4"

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
        assert plan["risk_profile"] == "R3"
        assert plan["affected_invariants"] == [
            "INV-AUDIT",
            "INV-LIFECYCLE",
            "INV-MUTATION",
            "INV-PATH",
            "INV-TENANT",
        ]

    def test_policy_files_are_classified_as_high_risk_governance_changes(self) -> None:
        plan = build_plan(
            [{"status": "M", "path": "docs/verification/change-mapping.json"}],
            self.policy,
        )
        assert plan["risk_profile"] == "R2"
        assert (
            "risk-planner-and-mapping-policy"
            in plan["classified_paths"][0]["matched_rule_ids"]
        )

    def test_unknown_package_inside_known_component_still_uses_fallback(self) -> None:
        plan = build_plan(
            [{"status": "M", "path": "file-engine/internal/newsecurity/token.go"}],
            self.policy,
        )
        assert plan["risk_profile"] == "R3"
        assert plan["invariant_assessment"] == "incomplete"
        assert (
            "file-engine-component" in plan["classified_paths"][0]["matched_rule_ids"]
        )
        assert "file-engine/internal/newsecurity/token.go" in plan["unmapped_paths"]

    def test_known_setup_documentation_uses_explicit_low_risk_mapping(self) -> None:
        plan = build_plan(
            [{"status": "M", "path": "docs/setup.md"}],
            self.policy,
        )
        assert plan["risk_profile"] == "R0"
        assert plan["unmapped_paths"] == []

    def test_empty_diff_is_explicit_and_lowest_risk(self) -> None:
        plan = build_plan([], self.policy)
        assert plan["risk_profile"] == "R0"
        assert plan["path_count"] == 0
        assert plan["planned_verification"] == []

    def test_name_status_parser_handles_add_delete_rename_and_copy(self) -> None:
        raw = b"A\0new.txt\0D\0old.txt\0R100\0before.go\0after.go\0C090\0source.go\0copy.go\0"
        changes = parse_name_status(raw)
        assert len(changes) == 4
        assert changes[2]["old_path"] == "before.go"
        assert changes[2]["new_path"] == "after.go"
        assert changes[3]["status"] == "C090"

    def test_markdown_summary_escapes_untrusted_path_characters(self) -> None:
        path = "unmapped|path`name\nsecond-line"
        plan = build_plan([{"status": "M", "path": path}], self.policy)
        summary = markdown_summary(plan)
        assert "unmapped\\|path\u02cbname\\nsecond-line" in summary

    def test_name_status_parser_rejects_non_utf8_path(self) -> None:
        with self.assertRaises(PlanError):  # noqa: PT027
            parse_name_status(b"M\0\xff\0")

    def test_name_status_parser_rejects_truncated_rename(self) -> None:
        with self.assertRaises(PlanError):  # noqa: PT027
            parse_name_status(b"R100\0only-one-path\0")

    def test_name_status_parser_rejects_malformed_rename_status(self) -> None:
        with self.assertRaises(PlanError):  # noqa: PT027
            parse_name_status(b"R\\0old.go\\0new.go\\0")

    def test_name_status_parser_rejects_unknown_status(self) -> None:
        with self.assertRaises(PlanError):  # noqa: PT027
            parse_name_status(b"Z\0path.txt\0")

    def test_invalid_repository_path_fails_closed(self) -> None:
        with self.assertRaises(PlanError):  # noqa: PT027
            build_plan([{"status": "M", "path": "../outside.txt"}], self.policy)

    def test_resolve_repo_path_rejects_paths_outside_policy_dir(self) -> None:
        bad_paths = [
            "",
            "   ",
            "docs/verification/change-mapping.json\x00.txt",
            "docs\\verification\\change-mapping.json",
            "docs/verification/../invariants.md",
            "/etc/passwd",
            "README.md",
            "docs/verification",
            "docs/verification/.",
            "docs/verification/script.py",
        ]
        for bad_path in bad_paths:
            with (
                self.subTest(path=bad_path),
                self.assertRaises(PlanError),  # noqa: PT027
            ):
                _resolve_repo_path(bad_path, "Mapping policy")

    def test_load_policy_rejects_non_canonical_invariant_catalog_and_symlinks(
        self,
    ) -> None:
        policy_data = json.loads(POLICY.read_text(encoding="utf-8"))
        with tempfile.TemporaryDirectory() as tmpdir:
            repo_root = Path(tmpdir).resolve()
            policy_dir = repo_root / "docs" / "verification"
            policy_dir.mkdir(parents=True)
            invariants_target = policy_dir / "invariants.md"
            invariants_target.write_text(
                (ROOT / "docs" / "verification" / "invariants.md").read_text(
                    encoding="utf-8"
                ),
                encoding="utf-8",
            )
            outside_file = repo_root / "secret.json"
            outside_file.write_text(json.dumps(policy_data), encoding="utf-8")

            with mock.patch.multiple(
                verification_plan,
                REPOSITORY_ROOT=repo_root,
                ALLOWED_POLICY_DIR=policy_dir,
                UNRESOLVED_POLICY_DIR=policy_dir,
            ):
                for bad_catalog in (
                    "/etc/passwd",
                    "README.md",
                    "docs/verification/other.md",
                    "docs/verification/../verification/invariants.md",
                ):
                    bad_policy = policy_dir / "bad-mapping.json"
                    bad_policy.write_text(
                        json.dumps({**policy_data, "invariant_catalog": bad_catalog}),
                        encoding="utf-8",
                    )
                    with (
                        self.subTest(catalog=bad_catalog),
                        self.assertRaisesRegex(  # noqa: PT027
                            PlanError, "canonical invariant catalogue"
                        ),
                    ):
                        load_policy("docs/verification/bad-mapping.json")

                symlink_policy = policy_dir / "symlink-mapping.json"
                symlink_policy.symlink_to(outside_file)
                with self.assertRaisesRegex(  # noqa: PT027
                    PlanError, "Unable to read Mapping policy"
                ):
                    load_policy("docs/verification/symlink-mapping.json")

                symlink_dir = policy_dir / "nested"
                symlink_dir.symlink_to(repo_root)
                with self.assertRaisesRegex(  # noqa: PT027
                    PlanError, "Unable to read Mapping policy"
                ):
                    load_policy("docs/verification/nested/secret.json")

                valid_policy = policy_dir / "change-mapping.json"
                valid_policy.write_text(json.dumps(policy_data), encoding="utf-8")
                loaded = load_policy("docs/verification/change-mapping.json")
                assert loaded["schema_version"] == 1

    def test_e2e_script_mapping_matches_ci_triggered_jobs(self) -> None:
        for path in ("scripts/e2e/upload_lifecycle.sh", "scripts/e2e/run_oidc_profile.sh"):
            with self.subTest(path=path):
                plan = build_plan([{"status": "M", "path": path}], self.policy)
                planned_ids = {item["id"] for item in plan["planned_verification"]}
                assert {"upload-lifecycle-e2e", "oidc-profile-e2e", "ci-integration-e2e"} <= planned_ids
                assert plan["unmapped_paths"] == []

        ci = (WORKFLOWS / "ci.yml").read_text(encoding="utf-8")
        filter_config = yaml_block(yaml_block(ci, "changes", 2), "files_yaml", 10)
        assert "              - 'scripts/e2e/**'" in yaml_block(filter_config, "infra", 12).splitlines()
        for job_id in ("upload-lifecycle-e2e", "oidc-e2e"):
            with self.subTest(job=job_id):
                condition = yaml_block(yaml_block(ci, job_id, 2), "if", 4)
                assert "needs.changes.outputs.infra == 'true'" in condition

    def test_infrastructure_deployment_paths_exclude_ci_gated_e2e_checks(self) -> None:
        for path in (
            "infra/keycloak/realm.json",
            "k8s/kind/cluster.yaml",
            "deploy/manifest.yml",
            "terraform/main.tf",
        ):
            with self.subTest(path=path):
                plan = build_plan([{"status": "M", "path": path}], self.policy)
                planned_ids = {item["id"] for item in plan["planned_verification"]}
                assert "oidc-profile-e2e" not in planned_ids
                assert "upload-lifecycle-e2e" not in planned_ids
                assert "ci-integration-e2e" not in planned_ids
                assert "security-scan" in planned_ids
                assert "supply-chain-validation" in planned_ids
                matched = plan["classified_paths"][0]["matched_rule_ids"]
                assert "infrastructure-and-deployment" in matched

    def test_ci_e2e_trigger_paths_keep_ci_gated_e2e_checks(self) -> None:
        plan = build_plan(
            [{"status": "M", "path": "scripts/e2e/run_oidc_profile.sh"}], self.policy
        )
        planned_ids = {item["id"] for item in plan["planned_verification"]}
        assert {"ci-integration-e2e", "oidc-profile-e2e", "upload-lifecycle-e2e"}.issubset(
            planned_ids
        )
        matched = plan["classified_paths"][0]["matched_rule_ids"]
        assert "ci-e2e-trigger-paths" in matched
    def test_formal_model_paths_map_to_the_advisory_model_activity(self) -> None:
        paths = [
            "scripts/verification/run-upload-scan-gate-model.sh",
            "docs/verification/models/upload-scan-gate/UploadScanGate.tla",
            "docs/verification/models/upload-scan-gate/UploadScanGate.negative.cfg",
            "docs/verification/upload-scan-gate-conformance.md",
            f".github/workflows/{MODEL_WORKFLOW}",
            ".github/workflows/ci.yml",
        ]
        for path in paths:
            with self.subTest(path=path):
                plan = build_plan([{"status": "M", "path": path}], self.policy)
                activities = {item["id"]: item for item in plan["planned_verification"]}
                assert MODEL_ACTIVITY in activities
                assert activities[MODEL_ACTIVITY]["availability"] == "automated_advisory"
                assert {"INV-LIFECYCLE", "INV-MUTATION"} <= set(plan["affected_invariants"])
                assert {"file-engine", "governance", "upload"} <= set(plan["affected_areas"])
                assert plan["risk_profile"] == "R2"
                assert plan["minimum_gauntlet_level"] == "L3"
                assert plan["invariant_assessment"] == "mapped_paths_only"

    def test_formal_model_activity_does_not_match_neighboring_paths(self) -> None:
        for path in (
            "scripts/verification-extra/check.sh",
            "docs/verification/models/upload-scan-gate-extra/Model.tla",
            "docs/verification/upload-scan-gate-conformance.md.bak",
            ".github/workflows/go-fuzz.yml",
        ):
            with self.subTest(path=path):
                plan = build_plan([{"status": "M", "path": path}], self.policy)
                assert MODEL_ACTIVITY not in {item["id"] for item in plan["planned_verification"]}

    def test_evidence_operations_is_mapped_as_verification_policy(self) -> None:
        plan = build_plan(
            [{"status": "A", "path": "docs/verification/evidence-operations.md"}],
            self.policy,
        )
        assert plan["unmapped_paths"] == []
        assert plan["risk_profile"] == "R2"
        assert plan["affected_areas"] == ["governance"]
        assert plan["affected_invariants"] == []
        assert "doc-drift-check" in {item["id"] for item in plan["planned_verification"]}

    def test_model_ci_filter_matches_planner_and_keeps_job_advisory(self) -> None:
        ci = (WORKFLOWS / "ci.yml").read_text(encoding="utf-8")
        changes = yaml_block(ci, "changes", 2)
        assert "verification_model: ${{ steps.filter.outputs.verification_model_any_changed }}" in yaml_block(
            changes, "outputs", 4
        )
        filter_config = yaml_block(changes, "files_yaml", 10)
        model_filter = yaml_block(filter_config, "verification_model", 12)
        workflow_patterns = set(re.findall(r"^\s+- '([^']+)'$", model_filter, re.MULTILINE))
        planner_patterns = next(
            rule["patterns"] for rule in self.policy["rules"] if rule["id"] == "upload-scan-gate-formal-model"
        )
        assert workflow_patterns == set(planner_patterns)

        model = yaml_block(ci, MODEL_ACTIVITY, 2)
        assert yaml_block(model, "needs", 4).strip() == "needs: changes"
        assert yaml_block(model, "if", 4).strip() == "if: ${{ needs.changes.outputs.verification_model == 'true' }}"
        gate_dependencies = yaml_block(yaml_block(ci, "pr-merge-gate", 2), "needs", 4)
        assert MODEL_ACTIVITY not in gate_dependencies

    def test_dedicated_model_workflow_runs_weekly_or_manually(self) -> None:
        scheduled = (WORKFLOWS / MODEL_WORKFLOW).read_text(encoding="utf-8")
        triggers = yaml_block(scheduled, "on", 0)
        assert set(re.findall(r"^  (\w+):", triggers, re.MULTILINE)) == {"schedule", "workflow_dispatch"}
        cron_entries = re.findall(r"^\s+- cron: '([^']+)'", yaml_block(triggers, "schedule", 2), re.MULTILINE)
        assert cron_entries == ["0 4 * * 1"]

    def test_both_model_jobs_preserve_failure_and_upload_logs(self) -> None:
        for workflow, job_id in (("ci.yml", MODEL_ACTIVITY), (MODEL_WORKFLOW, "model-check")):
            with self.subTest(workflow=workflow):
                job = yaml_block((WORKFLOWS / workflow).read_text(encoding="utf-8"), job_id, 2)
                assert yaml_block(job, "timeout-minutes", 4).strip() == "timeout-minutes: 5"
                steps = re.split(r"^      - ", yaml_block(job, "steps", 4), flags=re.MULTILINE)
                runner_command = f"bash scripts/verification/run-{MODEL_ACTIVITY}.sh"
                runner_index = next(
                    (i for i, step in enumerate(steps) if runner_command in step),
                    None,
                )
                upload_index = next(
                    (i for i, step in enumerate(steps) if "uses: actions/upload-artifact@" in step),
                    None,
                )
                assert runner_index is not None, "Model runner step is missing"
                assert upload_index is not None, "Model evidence upload step is missing"
                assert runner_index < upload_index

                runner = steps[runner_index]
                assert "shell: bash" in runner
                assert re.search(
                    r"set -euo pipefail\s+"
                    r"bash scripts/verification/run-upload-scan-gate-model\.sh\s+"
                    r'2>&1\s*\|\s*tee\s+"?\$(\{RUNNER_TEMP\}|RUNNER_TEMP)/upload-scan-gate-model\.log"?',
                    runner,
                )
                upload = steps[upload_index]
                assert "if: always()" in upload
                assert "path: ${{ runner.temp }}/upload-scan-gate-model.log" in upload
                assert re.search(r"^\s+retention-days: 30$", upload, re.MULTILINE)


if __name__ == "__main__":
    unittest.main(verbosity=2)
