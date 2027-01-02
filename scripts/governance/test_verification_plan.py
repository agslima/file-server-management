#!/usr/bin/env python3
"""Adversarial tests for the report-only verification planner."""

from __future__ import annotations

import json
import os
import re
import subprocess
import sys
import tempfile
import unittest
from collections.abc import Iterator, Mapping
from contextlib import contextmanager
from fnmatch import fnmatchcase
from pathlib import Path
from typing import Any
from unittest import mock

import yaml

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts" / "governance"))

import verification_plan  # noqa: E402
from pr_label_plan import build_label_plan  # noqa: E402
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


@contextmanager
def _expect_plan_error(match: str | None = None) -> Iterator[None]:
    try:
        yield
    except PlanError as exc:
        if match is not None and not re.search(match, str(exc)):
            raise AssertionError(f"{match!r} did not match {str(exc)!r}") from exc
    else:
        raise AssertionError("Expected PlanError")


def _load_yaml_mapping(path: Path) -> dict[str, Any]:
    """Load a workflow YAML file as a mapping."""
    loaded = yaml.safe_load(path.read_text(encoding="utf-8"))
    assert isinstance(loaded, dict), f"Expected YAML mapping in {path}"
    return loaded


def _workflow_triggers(workflow_doc: Mapping[Any, Any]) -> dict[str, Any]:
    """Return workflow triggers, accounting for PyYAML's YAML 1.1 `on` -> True key."""
    triggers = workflow_doc.get("on")
    if triggers is None:
        triggers = workflow_doc.get(True)
    assert isinstance(triggers, dict), "Expected workflow triggers mapping"
    return triggers


def _load_changes_filter_patterns(ci_doc: dict[str, Any]) -> dict[str, list[str]]:
    """Parse the nested `files_yaml` block from the `changes` job filter step."""
    steps = ci_doc["jobs"]["changes"]["steps"]
    filter_step = next(
        (
            step
            for step in steps
            if isinstance(step, dict) and "files_yaml" in step.get("with", {})
        ),
        None,
    )
    assert filter_step is not None, "Missing files_yaml filter step in changes job"
    parsed = yaml.safe_load(filter_step["with"]["files_yaml"])
    assert isinstance(parsed, dict), "Expected files_yaml to parse into a mapping"
    return parsed


def _needs_list(job: dict[str, Any]) -> list[str]:
    """Normalize a GitHub Actions `needs` field into a list of job IDs."""
    needs = job.get("needs")
    if needs is None:
        return []
    if isinstance(needs, str):
        return [needs]
    assert isinstance(needs, list), "Expected needs to be a string or list"
    return needs


def _normalized_run_lines(step: dict[str, Any]) -> list[str]:
    run_script = step.get("run")
    if not isinstance(run_script, str):
        return []
    normalized: list[str] = []
    for raw_line in run_script.splitlines():
        line = raw_line.strip()
        if not line or line.startswith("#"):
            continue
        line = re.sub(
            r"^uv run(?:\s+--project\s+\S+|\s+--no-sync|\s+--locked)*\s+",
            "",
            line,
        )
        line = re.sub(r"^python(?=\s+-)", "python3", line)
        normalized.append(line)
    return normalized


class VerificationPlanTests(unittest.TestCase):
    policy: dict[str, Any]

    @classmethod
    def setUpClass(cls) -> None:
        cls.policy = load_policy(str(POLICY))

    def test_go_coverage_requires_postgres_acl_execution(self) -> None:
        job = _load_yaml_mapping(WORKFLOWS / "ci.yml")["jobs"]["coverage-go"]
        assert job["permissions"] == {"contents": "read"}
        assert job["timeout-minutes"] == 20
        postgres = job["services"]["postgres"]
        assert re.fullmatch(r"postgres:16@sha256:[0-9a-f]{64}", postgres["image"])
        assert postgres["ports"] == ["127.0.0.1:5432:5432"]
        generate = next(
            step
            for step in job["steps"]
            if step.get("name") == "Generate File Engine coverage profile"
        )
        assert "FILEENGINE_TEST_POSTGRES_DSN" in generate["env"]
        assert generate["env"]["PGPASSWORD"] == postgres["env"]["POSTGRES_PASSWORD"]
        assert "-json -count=1" in generate["run"]
        assert (
            'tee "${RUNNER_TEMP}/file-engine-coverage-tests.jsonl"' in generate["run"]
        )
        guard = next(
            step
            for step in job["steps"]
            if step.get("name") == "Require PostgreSQL ACL coverage execution"
        )
        required = (
            "TestPostgresACLStore",
            "TestPostgresACLInvalidPermissions",
            "TestPostgresACLRejectsIncompleteResults",
            "TestPostgresACLBatchPreservesExplicitDenials",
            "TestPostgresACLDatabaseErrorsRemainWrapped",
            "TestPostgresACLCanceledContext",
        )
        events = [
            {
                "Package": "github.com/agslima/file-server-management/file-engine/internal/auth",
                "Test": name,
                "Action": "pass",
            }
            for name in required
        ]
        cases = {
            "pass": events,
            "missing": events[1:],
            "empty": [],
            "skipped": [events[0] | {"Action": "skip"}, *events[1:]],
            "failed": [events[0] | {"Action": "fail"}, *events[1:]],
            "subtest skipped": [
                *events,
                events[0] | {"Test": required[0] + "/case", "Action": "skip"},
            ],
            "wrong package": [
                event | {"Package": "unrelated/package"} for event in events
            ],
        }
        with tempfile.TemporaryDirectory() as tmp:
            report = Path(tmp) / "file-engine-coverage-tests.jsonl"
            for name, data in cases.items():
                with self.subTest(name=name):
                    report.write_text(
                        "".join(json.dumps(event) + "\n" for event in data),
                        encoding="utf-8",
                    )
                    result = subprocess.run(
                        ["bash", "-c", guard["run"]],
                        env=dict(os.environ, RUNNER_TEMP=tmp),
                        capture_output=True,
                        text=True,
                        timeout=10,
                        check=False,
                    )
                    self.assertEqual(
                        result.returncode == 0, name == "pass", result.stderr
                    )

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

    def test_stale_label_plan_skips_all_consumers_and_app_token(self) -> None:
        workflow = _load_yaml_mapping(WORKFLOWS / "pr-labels.yml")
        events = _workflow_triggers(workflow)["pull_request_target"]["types"]
        assert {"labeled", "unlabeled"}.isdisjoint(events)
        steps = workflow["jobs"]["plan-and-reconcile"]["steps"]
        plan = next(step for step in steps if step.get("id") == "plan")
        assert plan["uses"] == "./.github/actions/fetch-pr-verification-plan"
        assert plan["with"]["skip-stale"] is True
        fresh = "steps.plan.outputs.stale != 'true'"
        write = fresh + " && vars.PR_LABEL_WRITES_ENABLED == 'true'"
        consumers = steps[steps.index(plan) + 1 :]
        assert {step["name"]: step.get("if") for step in consumers} == {
            "Generate deterministic advisory label plan": fresh,
            "Publish label plan summary": fresh,
            "Preview reconciliation (read-only)": fresh
            + " && vars.PR_LABEL_WRITES_ENABLED != 'true'",
            "Create narrowly scoped GitHub App token": write,
            "Reconcile bot-owned labels": write,
        }

    def test_auth_mutation_pilot_workflow_alignment(self) -> None:
        workflow = _load_yaml_mapping(WORKFLOWS / "go-mutation-test.yml")
        triggers = _workflow_triggers(workflow)
        assert set(triggers) == {"pull_request", "workflow_dispatch"}
        paths = set(triggers["pull_request"]["paths"])
        assert ".github/actions/go-mutation/**" in paths
        assert workflow["permissions"] == {"contents": "read"}
        for package in ("auth", "authz"):
            with self.subTest(package=package):
                assert f"file-engine/internal/{package}/**" in paths
                assert (
                    f"docs/evidence/mutation_pilot_report_internal_{package}.md"
                    in paths
                )
                job = workflow["jobs"][f"mutation-{package}"]
                assert not _needs_list(job)
                assert job["strategy"]["fail-fast"] is False
                assert job["strategy"]["matrix"]["attempt"] == [1, 2, 3]
                assert job["timeout-minutes"] == 15
                assert ("postgres" in job.get("services", {})) == (package == "auth")
                step = next(
                    s
                    for s in job["steps"]
                    if s.get("uses") == "./.github/actions/go-mutation"
                )
                assert step["with"]["package"] == package
                has_dsn = "FILEENGINE_TEST_POSTGRES_DSN" in step.get("env", {})
                assert has_dsn == (package == "auth")

        for path in (
            "file-engine/internal/auth/jwt.go",
            "file-engine/tests/integration/postgres_auth_test.go",
            "file-engine/tests/integration/postgres_test_helpers.go",
            "file-engine/db/migrations/0001_create_acl_entries.sql",
            "file-engine/db/migrations/0002_create_tenant_identity_tables.sql",
        ):
            with self.subTest(path=path):
                if not path.startswith("file-engine/internal/"):
                    assert path in paths
                plan = build_plan([{"status": "M", "path": path}], self.policy)
                assert plan["risk_profile"] == "R3"
                assert plan["minimum_gauntlet_level"] == "L4"
                assert plan["affected_invariants"] == ["INV-AUTHZ", "INV-TENANT"]
                assert "authz-mutation-pilot" in {
                    item["id"] for item in plan["planned_verification"]
                }

    def test_scanner_mutation_workflow_alignment(self) -> None:
        workflow = _load_yaml_mapping(WORKFLOWS / "go-mutation-test.yml")
        paths = set(_workflow_triggers(workflow)["pull_request"]["paths"])
        assert "file-engine/internal/adapters/security/**" in paths
        assert "docs/evidence/mutation_pilot_report_scanner.md" in paths

        scanner = workflow["jobs"]["mutation-scanner"]
        claims = workflow["jobs"]["scanner-claims"]
        for job in (scanner, claims):
            assert not _needs_list(job)
            assert "if" not in job
            assert job["timeout-minutes"] == 20
        assert scanner["strategy"]["fail-fast"] is False
        assert scanner["strategy"]["matrix"]["attempt"] == [1, 2, 3]
        step = next(
            s
            for s in scanner["steps"]
            if s.get("uses") == "./.github/actions/go-mutation"
        )
        assert step["with"] == {
            "package": "scanner",
            "attempt": "${{ matrix.attempt }}",
        }
        assert claims["continue-on-error"] is True

        action = _load_yaml_mapping(
            ROOT / ".github" / "actions" / "go-mutation" / "action.yml"
        )
        mutation = next(s for s in action["runs"]["steps"] if s.get("id") == "mutation")
        assert "scanner) target=./internal/adapters/security;" in mutation["run"]
        assert "timeout 10m gremlins unleash" in mutation["run"]
        assert mutation["continue-on-error"] is True

        ci = _load_yaml_mapping(WORKFLOWS / "ci.yml")
        assert {"mutation-scanner", "scanner-claims"}.isdisjoint(
            _needs_list(ci["jobs"]["pr-merge-gate"])
        )

    def test_upload_mutation_workflow_alignment(self) -> None:
        workflow = _load_yaml_mapping(WORKFLOWS / "go-mutation-test.yml")
        paths = set(_workflow_triggers(workflow)["pull_request"]["paths"])
        assert {
            "file-engine/internal/services/upload_service.go",
            "file-engine/internal/services/upload_service_test.go",
            "file-engine/internal/services/content_identity_test.go",
        }.issubset(paths)
        upload = workflow["jobs"]["mutation-upload"]
        claims = workflow["jobs"]["upload-claims"]
        assert upload["strategy"]["matrix"]["attempt"] == [1, 2, 3]
        assert upload["strategy"]["fail-fast"] is False
        assert claims["continue-on-error"] is True
        claim_run = "\n".join(s.get("run", "") for s in claims["steps"])
        assert "missing or skipped required tests" in claim_run
        assert "exact unmodified test did not pass" in claim_run
        for job in (upload, claims):
            assert not _needs_list(job)
            assert "services" not in job
            assert "MUTATION_POSTGRES_PASSWORD" not in str(job)
        step = next(
            s
            for s in upload["steps"]
            if s.get("uses") == "./.github/actions/go-mutation"
        )
        assert step["with"] == {"package": "upload", "attempt": "${{ matrix.attempt }}"}
        action = _load_yaml_mapping(
            ROOT / ".github" / "actions" / "go-mutation" / "action.yml"
        )
        mutation = next(s for s in action["runs"]["steps"] if s.get("id") == "mutation")
        assert mutation["continue-on-error"] is True
        assert "--dry-run" in mutation["run"]
        assert "--mutant" in mutation["run"]
        assert "selected-ids.txt" in mutation["run"]
        assert "judged-ids.txt" in mutation["run"]
        assert "FSM_UPLOAD_MUTATION=1 timeout 10m gremlins unleash" in mutation["run"]
        ci = _load_yaml_mapping(WORKFLOWS / "ci.yml")
        assert {"mutation-upload", "upload-claims"}.isdisjoint(
            _needs_list(ci["jobs"]["pr-merge-gate"])
        )

    def test_recovery_mutation_workflow_alignment(self) -> None:
        workflow = _load_yaml_mapping(WORKFLOWS / "go-mutation-test.yml")
        paths = set(_workflow_triggers(workflow)["pull_request"]["paths"])
        assert {
            "file-engine/internal/services/publication.go",
            "file-engine/internal/services/publication_test.go",
            "file-engine/internal/services/stage_owner.go",
            "file-engine/internal/services/stage_owner_test.go",
            "file-engine/internal/services/stage_cleanup.go",
            "file-engine/internal/services/stage_cleanup_test.go",
            "file-engine/internal/services/recovery_decision_test.go",
        }.issubset(paths)
        recovery = workflow["jobs"]["mutation-recovery"]
        claims = workflow["jobs"]["recovery-claims"]
        assert recovery["strategy"]["matrix"]["attempt"] == [1, 2, 3]
        assert recovery["strategy"]["fail-fast"] is False
        assert claims["continue-on-error"] is True
        claim_run = "\n".join(s.get("run", "") for s in claims["steps"])
        assert "missing or skipped required tests" in claim_run
        assert "exact unmodified test did not pass" in claim_run
        for job in (recovery, claims):
            assert not _needs_list(job)
            assert "services" not in job
            assert "MUTATION_POSTGRES_PASSWORD" not in str(job)
        step = next(
            s
            for s in recovery["steps"]
            if s.get("uses") == "./.github/actions/go-mutation"
        )
        assert step["with"] == {"package": "recovery", "attempt": "${{ matrix.attempt }}"}
        action = _load_yaml_mapping(
            ROOT / ".github" / "actions" / "go-mutation" / "action.yml"
        )
        mutation = next(s for s in action["runs"]["steps"] if s.get("id") == "mutation")
        assert mutation["continue-on-error"] is True
        assert "--dry-run" in mutation["run"]
        assert "--mutant" in mutation["run"]
        assert "selected-ids.txt" in mutation["run"]
        assert "judged-ids.txt" in mutation["run"]
        assert "FSM_UPLOAD_MUTATION=1 timeout 15m gremlins unleash" in mutation["run"]
        ci = _load_yaml_mapping(WORKFLOWS / "ci.yml")
        assert {"mutation-recovery", "recovery-claims"}.isdisjoint(
            _needs_list(ci["jobs"]["pr-merge-gate"])
        )

    def test_local_storage_mutation_workflow_alignment(self) -> None:
        workflow = _load_yaml_mapping(WORKFLOWS / "go-mutation-test.yml")
        paths = set(_workflow_triggers(workflow)["pull_request"]["paths"])
        assert "file-engine/internal/adapters/storage/local/**" in paths
        job = workflow["jobs"]["mutation-local-storage"]
        claims = workflow["jobs"]["local-storage-claims"]
        assert job["strategy"]["matrix"]["attempt"] == [1, 2, 3]
        assert job["strategy"]["fail-fast"] is False
        assert claims["continue-on-error"] is True
        assert not _needs_list(job) and not _needs_list(claims)
        step = next(
            s for s in job["steps"] if s.get("uses") == "./.github/actions/go-mutation"
        )
        assert step["with"]["package"] == "local-storage"
        assert "MUTATION_POSTGRES_PASSWORD" not in str(job)
        ci = _load_yaml_mapping(WORKFLOWS / "ci.yml")
        assert {"mutation-local-storage", "local-storage-claims"}.isdisjoint(
            _needs_list(ci["jobs"]["pr-merge-gate"])
        )
        plan = build_plan(
            [{"status": "M", "path": "file-engine/internal/adapters/storage/local/paths.go"}],
            self.policy,
        )
        assert plan["risk_profile"] == "R3"
        assert "local-storage-mutation" in {
            item["id"] for item in plan["planned_verification"]
        }

    def test_worker_mutation_workflow_alignment(self) -> None:
        workflow = _load_yaml_mapping(WORKFLOWS / "go-mutation-test.yml")
        paths = set(_workflow_triggers(workflow)["pull_request"]["paths"])
        assert "file-engine/internal/app/tasks/**" in paths
        job = workflow["jobs"]["mutation-worker"]
        claims = workflow["jobs"]["worker-claims"]
        assert job["strategy"]["matrix"]["attempt"] == [1, 2, 3]
        assert job["strategy"]["fail-fast"] is False
        assert claims["continue-on-error"] is True
        assert not _needs_list(job) and not _needs_list(claims)
        step = next(
            s for s in job["steps"] if s.get("uses") == "./.github/actions/go-mutation"
        )
        assert step["with"]["package"] == "worker"
        assert "MUTATION_POSTGRES_PASSWORD" not in str(job)
        ci = _load_yaml_mapping(WORKFLOWS / "ci.yml")
        assert {"mutation-worker", "worker-claims"}.isdisjoint(
            _needs_list(ci["jobs"]["pr-merge-gate"])
        )
        plan = build_plan(
            [
                {"status": "M", "path": "docs/setup.md"},
                {"status": "M", "path": "file-engine/internal/app/tasks/processor.go"},
            ],
            self.policy,
        )
        assert plan["risk_profile"] == "R3"
        assert plan["minimum_gauntlet_level"] == "L4"
        assert "worker-mutation" in {
            item["id"] for item in plan["planned_verification"]
        }

    def test_mutation_postgres_password_is_scoped_to_auth(self) -> None:
        workflow = _load_yaml_mapping(WORKFLOWS / "go-mutation-test.yml")
        auth = workflow["jobs"]["mutation-auth"]
        expected_expression = "${{ secrets.MUTATION_POSTGRES_PASSWORD }}"
        assert (
            auth["services"]["postgres"]["env"]["POSTGRES_PASSWORD"]
            == expected_expression
        )
        step = next(
            s for s in auth["steps"] if s.get("uses") == "./.github/actions/go-mutation"
        )
        assert step["env"]["PGPASSWORD"] == expected_expression
        assert step["env"]["FILEENGINE_TEST_POSTGRES_DSN"].startswith(
            "postgres://fileengine@"
        )
        assert (
            "github.event.pull_request.head.repo.full_name == github.repository"
            in auth["if"]
        )
        assert "MUTATION_POSTGRES_PASSWORD" not in str(
            workflow["jobs"]["mutation-authz"]
        )
        assert "MUTATION_POSTGRES_PASSWORD" not in str(workflow["env"])

    def test_mutation_action_preserves_inconclusive_attempts(self) -> None:
        action = _load_yaml_mapping(
            ROOT / ".github" / "actions" / "go-mutation" / "action.yml"
        )
        steps = action["runs"]["steps"]
        by_id = {step["id"]: step for step in steps if "id" in step}
        for key in ("install", "prerequisite", "mutation"):
            assert by_id[key]["continue-on-error"] is True
        assert by_id["prerequisite"]["if"] == "steps.install.outcome == 'success'"
        assert by_id["mutation"]["if"] == "steps.prerequisite.outcome == 'success'"
        record, upload = steps[-2:]
        assert record["if"] == upload["if"] == "always()"
        assert upload["uses"].startswith("actions/upload-artifact@")
        assert upload["with"]["retention-days"] == 30
        for dimension in (
            "inputs.package",
            "github.run_id",
            "github.run_attempt",
            "inputs.attempt",
        ):
            assert dimension in upload["with"]["name"]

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
                {"status": "M", "path": "file-engine/internal/app/tasks/audit_emitters.go"},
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

    def test_scanner_boundary_rules(self) -> None:
        publication = {"INV-LIFECYCLE", "INV-MUTATION"}
        all_domains = publication | {"INV-AUTHZ", "INV-TENANT", "INV-PATH", "INV-AUDIT"}
        deployment = {"security-scan", "supply-chain-validation"}
        engine = {"go-checks", "go-coverage", "ledger-baseline", "upload-lifecycle-e2e"}
        # Assert each path in isolation. An aggregate R3 can hide a missing mapping.
        cases = [
            (
                "critical-malware-scanner-adapters",
                (
                    "file-engine/internal/adapters/security/clamav_scanner.go",
                    "file-engine/internal/adapters/security/clamav_scanner_test.go",
                    "file-engine/internal/adapters/security/malware_scanner_stub.go",
                ),
                "R3",
                publication,
                {"upload", "file-engine"},
                engine,
            ),
            (
                "critical-file-engine-composition",
                ("file-engine/internal/di/container.go",),
                "R3",
                all_domains,
                {"file-engine", "upload", "authz", "storage", "audit"},
                engine
                | {
                    "ci-integration-e2e",
                    "oidc-profile-e2e",
                    "storage-confinement-validation",
                    "audit-integrity-validation",
                },
            ),
            (
                "file-engine-composition-tests",
                ("file-engine/internal/di/container_test.go",),
                "R3",
                publication | {"INV-TENANT"},
                {"file-engine", "upload", "authz"},
                engine | {"oidc-profile-e2e"},
            ),
            (
                "production-deployment-profiles",
                ("env/.env.stage.example", "env/.env.prod.example"),
                "R3",
                all_domains,
                {"infrastructure", "upload", "authz", "storage", "audit"},
                deployment
                | {"storage-confinement-validation", "audit-integrity-validation"},
            ),
            (
                "development-scanner-fixtures",
                (
                    "env/.env.dev.example",
                    "docker-compose.yml",
                    "file-engine/docker-compose.yml",
                    "k8s/kind/file-server-kind.yaml",
                ),
                "R2",
                publication,
                {"infrastructure", "upload"},
                deployment,
            ),
            (
                "file-engine-verification-harness",
                ("file-engine/scripts/dev.sh",),
                "R2",
                all_domains - {"INV-AUDIT"},
                {"governance", "file-engine", "upload", "authz"},
                engine | {"go-fuzz-seed-corpus", "ci-integration-e2e"},
            ),
            (
                "deployment-security-contract",
                ("docs/deployment-profiles.md",),
                "R2",
                publication | {"INV-AUTHZ", "INV-AUDIT"},
                {"governance", "infrastructure", "upload"},
                {"doc-drift-check", "security-scan"},
            ),
            (
                "malware-gate-operations",
                ("docs/runbooks/malware-gate-operations.md",),
                "R2",
                publication | {"INV-PATH"},
                {"governance", "upload", "observability"},
                {"doc-drift-check", "storage-confinement-validation"},
            ),
        ]
        for rule, paths, risk, invariants, areas, checks in cases:
            for path in paths:
                with self.subTest(path=path):
                    plan = build_plan([{"status": "M", "path": path}], self.policy)
                    item = plan["classified_paths"][0]
                    assert rule in item["matched_rule_ids"]
                    assert plan["invariant_assessment"] == "mapped_paths_only"
                    assert plan["unmapped_paths"] == []
                    assert plan["risk_profile"] == risk
                    assert (
                        plan["minimum_gauntlet_level"]
                        == verification_plan.LEVEL_FOR_RISK[risk]
                    )
                    assert set(item["invariants"]) == invariants
                    assert areas <= set(item["areas"])
                    activities = set(item["check_ids"])
                    assert checks | {"adversarial-review"} <= activities
                    if risk == "R3":
                        assert {
                            "invariant-assurance-argument",
                            "implementation-conformance-review",
                        } <= activities
                    assert MODEL_ACTIVITY not in activities
                    if path.startswith(("env/", "k8s/")):
                        assert activities.isdisjoint(
                            {
                                "ci-integration-e2e",
                                "upload-lifecycle-e2e",
                                "oidc-profile-e2e",
                            }
                        )

    def test_scanner_rules_preserve_existing_matches(self) -> None:
        for path, existing in (
            ("docker-compose.yml", "ci-security-and-supply-chain"),
            ("k8s/kind/file-server-kind.yaml", "infrastructure-and-deployment"),
            ("file-engine/docker-compose.yml", "file-engine-component"),
            ("file-engine/internal/di/container.go", "file-engine-component"),
        ):
            with self.subTest(path=path):
                item = verification_plan.classify_path(path, self.policy)
                assert existing in item["matched_rule_ids"]
                if path.startswith("file-engine/"):
                    assert {"go-checks", "go-coverage"} <= set(item["check_ids"])

    def test_scanner_neighbors_keep_fallback_and_candidate_only_labels(self) -> None:
        scanner = {
            "status": "M",
            "path": "file-engine/internal/adapters/security/clamav_scanner.go",
        }
        known = build_plan([scanner, {"status": "M", "path": "README.md"}], self.policy)
        assert known["invariant_assessment"] == "mapped_paths_only"
        assert known["risk_profile"] == "R3"
        assert known["minimum_gauntlet_level"] == "L4"
        assert "triage: unmapped-paths" not in build_label_plan(known, 1, 0)["labels"]
        for path in (
            "file-engine/internal/adapters/security/new_adapter.go",
            "file-engine/internal/di/experimental.go",
            "file-engine/internal/di/container.go.bak",
            "env/.env.unknown.example",
            "docs/runbooks/unrelated.md",
            "file-engine/scripts/new-validation.sh",
        ):
            with self.subTest(path=path):
                neighbor = verification_plan.classify_path(path, self.policy)
                assert neighbor["unmapped"] is True
                assert neighbor["risk_profile"] == "R3"
                assert neighbor["gauntlet_level"] == "L4"
                assert neighbor["invariants"] == []
                assert neighbor["areas"] == []
                plan = build_plan([scanner, {"status": "A", "path": path}], self.policy)
                assert plan["unmapped_paths"] == [path]
                assert plan["invariant_assessment"] == "incomplete"
                assert plan["risk_profile"] == "R3"
                assert plan["minimum_gauntlet_level"] == "L4"
                assert len(plan["potentially_affected_invariants"]) == 6
                assert plan["affected_invariants"] == ["INV-LIFECYCLE", "INV-MUTATION"]
                assert set(self.policy["fallback"]["check_ids"]) <= {
                    a["id"] for a in plan["planned_verification"]
                }
                labels = build_label_plan(plan, 1, 0)["labels"]
                assert "triage: unmapped-paths" in labels
                assert [
                    label for label in labels if label.startswith("invariant: ")
                ] == [
                    "invariant: INV-LIFECYCLE",
                    "invariant: INV-MUTATION",
                ]

    def test_scanner_removal_and_relocation_keep_original_risk(self) -> None:
        old = "file-engine/internal/adapters/security/clamav_scanner.go"
        new = "file-engine/internal/di/unreviewed.go"
        for status in ("D", "R100", "C100"):
            with self.subTest(status=status):
                change = (
                    {"status": status, "path": old}
                    if status == "D"
                    else {
                        "status": status,
                        "old_path": old,
                        "new_path": new,
                    }
                )
                plan = build_plan([change], self.policy)
                assert plan["unmapped_paths"] == ([] if status == "D" else [new])
                assert plan["affected_invariants"] == ["INV-LIFECYCLE", "INV-MUTATION"]
                assert plan["risk_profile"] == "R3"
                assert plan["minimum_gauntlet_level"] == "L4"

    def test_pr_507_scanner_mapping_snapshots(self) -> None:
        # Recorded M paths at 2b4cbb5 and 1ab0484. No history or network required.
        initial = (
            "README.md",
            "docker-compose.yml",
            "docs/adr/0007-upload-staging-and-malware-gating.md",
            "docs/capability-ledger.md",
            "docs/deployment-profiles.md",
            "docs/runbooks/malware-gate-operations.md",
            "docs/setup.md",
            "docs/verification/invariants.md",
            "docs/verification/upload-scan-gate-conformance.md",
            "env/.env.dev.example",
            "env/.env.prod.example",
            "env/.env.stage.example",
            "file-engine/docker-compose.yml",
            "file-engine/internal/adapters/security/clamav_scanner.go",
            "file-engine/internal/adapters/security/clamav_scanner_test.go",
            "file-engine/internal/di/container.go",
            "file-engine/internal/di/container_test.go",
            "file-engine/scripts/dev.sh",
            "k8s/kind/file-server-kind.yaml",
        )
        final = (
            *initial,
            "docs/roadmap.md",
            "scripts/verification/run-upload-scan-gate-model.sh",
        )
        for paths, unknown in ((initial, []), (final, ["docs/roadmap.md"])):
            with self.subTest(count=len(paths)):
                changes = [{"status": "M", "path": path} for path in paths]
                plan = build_plan(changes, self.policy)
                assert plan["path_count"] == plan["change_count"] == len(paths)
                assert plan["unmapped_paths"] == unknown
                assert plan["invariant_assessment"] == (
                    "incomplete" if unknown else "mapped_paths_only"
                )
                assert len(plan["potentially_affected_invariants"]) == (
                    6 if unknown else 0
                )
                assert len(plan["affected_invariants"]) == 6
                assert plan["risk_profile"] == "R3"
                assert plan["minimum_gauntlet_level"] == "L4"
                assert plan["planner_mode"] == "report_only"
                assert plan["merge_gate_effect"] == "none"
                assert plan["existing_ci_unchanged"] is True
                assert MODEL_ACTIVITY in {a["id"] for a in plan["planned_verification"]}
                reversed_plan = build_plan(changes[::-1], self.policy)
                for key in (
                    "classified_paths",
                    "affected_areas",
                    "affected_invariants",
                    "planned_verification",
                ):
                    assert plan[key] == reversed_plan[key]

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
        with _expect_plan_error():
            parse_name_status(b"M\0\xff\0")

    def test_name_status_parser_rejects_truncated_rename(self) -> None:
        with _expect_plan_error():
            parse_name_status(b"R100\0only-one-path\0")

    def test_name_status_parser_rejects_malformed_rename_status(self) -> None:
        with _expect_plan_error():
            parse_name_status(b"R\\0old.go\\0new.go\\0")

    def test_name_status_parser_rejects_unknown_status(self) -> None:
        with _expect_plan_error():
            parse_name_status(b"Z\0path.txt\0")

    def test_invalid_repository_path_fails_closed(self) -> None:
        with _expect_plan_error():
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
                _expect_plan_error(),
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
                        _expect_plan_error("canonical invariant catalogue"),
                    ):
                        load_policy("docs/verification/bad-mapping.json")

                symlink_policy = policy_dir / "symlink-mapping.json"
                symlink_policy.symlink_to(outside_file)
                with _expect_plan_error("Unable to read Mapping policy"):
                    load_policy("docs/verification/symlink-mapping.json")

                symlink_dir = policy_dir / "nested"
                symlink_dir.symlink_to(repo_root)
                with _expect_plan_error("Unable to read Mapping policy"):
                    load_policy("docs/verification/nested/secret.json")

                valid_policy = policy_dir / "change-mapping.json"
                valid_policy.write_text(json.dumps(policy_data), encoding="utf-8")
                loaded = load_policy("docs/verification/change-mapping.json")
                assert loaded["schema_version"] == 1

    def test_e2e_script_mapping_matches_ci_triggered_jobs(self) -> None:
        for path in (
            "scripts/e2e/upload_lifecycle.sh",
            "scripts/e2e/run_oidc_profile.sh",
            "scripts/e2e/cross_tenant_acceptance.py",
        ):
            with self.subTest(path=path):
                plan = build_plan([{"status": "M", "path": path}], self.policy)
                planned_ids = {item["id"] for item in plan["planned_verification"]}
                assert {
                    "upload-lifecycle-e2e",
                    "oidc-profile-e2e",
                    "ci-integration-e2e",
                } <= planned_ids
                assert plan["unmapped_paths"] == []

        ci = _load_yaml_mapping(WORKFLOWS / "ci.yml")
        filters = _load_changes_filter_patterns(ci)
        assert "scripts/e2e/**" in filters["infra"]

        for job_id in ("upload-lifecycle-e2e", "oidc-e2e"):
            with self.subTest(job=job_id):
                condition = ci["jobs"][job_id]["if"]
                assert "needs.changes.outputs.infra == 'true'" in condition

    def test_stage7e_contract_paths_select_critical_assurance_and_both_suites(
        self,
    ) -> None:
        fixture = "backend/tests/Fixtures/create-folder-denials.json"
        ci = _load_yaml_mapping(WORKFLOWS / "ci.yml")
        filters = _load_changes_filter_patterns(ci)
        assert fixture in filters["file_engine"]
        assert any(fnmatchcase(fixture, pattern) for pattern in filters["backend"])
        for path in (
            fixture,
            "backend/tests/Unit/AuthorizationContractTest.php",
            "file-engine/internal/server/gateway_denial_contract_test.go",
            "scripts/e2e/cross-tenant.compose.yml",
            "scripts/e2e/cross_tenant_acceptance.py",
            "scripts/e2e/test_cross_tenant_acceptance.py",
        ):
            with self.subTest(path=path):
                plan = build_plan([{"status": "M", "path": path}], self.policy)
                assert plan["risk_profile"] == "R3"
                assert plan["minimum_gauntlet_level"] == "L4"
                assert {"INV-TENANT", "INV-AUTHZ"} <= set(plan["affected_invariants"])
                assert {
                    "backend-checks",
                    "backend-coverage",
                    "go-checks",
                    "ci-integration-e2e",
                    "ledger-baseline",
                } <= {item["id"] for item in plan["planned_verification"]}
        jobs = ci["jobs"]
        coverage = jobs["coverage-php"]
        assert coverage["if"] == "${{ needs.changes.outputs.backend == 'true' }}"
        assert coverage["permissions"] == {"contents": "read"}
        assert "coverage-php" not in _needs_list(jobs["pr-merge-gate"])
        assert "coverage-php" not in _needs_list(jobs["pre-e2e-gate"])
        upload = next(
            s
            for s in coverage["steps"]
            if s.get("name") == "Upload Backend Coverage to OtterWise"
        )
        assert "head.repo.full_name == github.repository" in upload["if"]
        assert "user.type != 'Bot'" in upload["if"]
        assert upload["with"]["component"] == "backend"
        assert re.fullmatch(r"[0-9a-f]{40}", upload["with"]["bash-uploader-sha"])
        assert str(upload["with"]["fail-on-errors"]).lower() == "true"
        acceptance = jobs["cl020-e2e"]
        assert any(
            "vs001_create_folder.sh" in s.get("run", "") for s in acceptance["steps"]
        )
        assert any(
            "python3 scripts/e2e/cross_tenant_acceptance.py" in s.get("run", "")
            for s in acceptance["steps"]
        )
        assert "cl020-e2e" in _needs_list(jobs["pr-merge-gate"])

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
        assert {
            "ci-integration-e2e",
            "oidc-profile-e2e",
            "upload-lifecycle-e2e",
        }.issubset(planned_ids)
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
                assert (
                    activities[MODEL_ACTIVITY]["availability"] == "automated_advisory"
                )
                assert {"INV-LIFECYCLE", "INV-MUTATION"} <= set(
                    plan["affected_invariants"]
                )
                assert {"file-engine", "governance", "upload"} <= set(
                    plan["affected_areas"]
                )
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
                assert MODEL_ACTIVITY not in {
                    item["id"] for item in plan["planned_verification"]
                }

    def test_evidence_operations_is_mapped_as_verification_policy(self) -> None:
        plan = build_plan(
            [{"status": "A", "path": "docs/verification/evidence-operations.md"}],
            self.policy,
        )
        assert plan["unmapped_paths"] == []
        assert plan["risk_profile"] == "R2"
        assert plan["affected_areas"] == ["governance"]
        assert plan["affected_invariants"] == []
        assert "doc-drift-check" in {
            item["id"] for item in plan["planned_verification"]
        }

    def test_verification_filters_include_deleted_files(self) -> None:
        ci = _load_yaml_mapping(WORKFLOWS / "ci.yml")
        filters = _load_changes_filter_patterns(ci)
        outputs = ci["jobs"]["changes"]["outputs"]
        policy = "verification_policy"
        model = "verification_model"
        groups = tuple(filters)
        authz = "file-engine/internal/authz/path_extract_test.go"
        alerts = "monitoring/alerts/file-engine-alerts.yml"
        ledger = "docs/capability-ledger.md"
        backend = "backend/app/Support/TraceHeaders.php"
        frontend = "frontend/app.js"
        engine = "file-engine/internal/logger/doc.go"
        infra = "scripts/e2e/demo_5_minute.sh"
        policy_test = "scripts/governance/test_branch_rules_policy.py"
        runner = "scripts/verification/run-upload-scan-gate-model.sh"
        cases: tuple[tuple[list[tuple[str, str]], set[str]], ...] = (
            (
                [("D", "file-engine/internal/auth/jwt_test.go")],
                {"file_engine", "authz"},
            ),
            ([("D", authz)], {"file_engine", "authz"}),
            (
                [
                    (
                        "D",
                        "file-engine/tests/integration/read_list_authz_integration_test.go",
                    )
                ],
                {"file_engine", "authz"},
            ),
            ([("D", alerts)], {"monitoring"}),
            ([("D", "observability/otel-collector-config.yaml")], {"monitoring"}),
            (
                [("D", "file-engine/internal/observability/metrics_test.go")],
                {"file_engine", "monitoring"},
            ),
            ([("D", ledger)], {"ledger"}),
            ([("D", authz), ("M", engine)], {"file_engine", "authz"}),
            ([("D", alerts), ("M", infra)], {"monitoring", "infra"}),
            ([("D", ledger), ("M", "README.md")], {"ledger"}),
            ([("D", backend)], {"backend"}),
            (
                [("D", "backend/tests/Fixtures/create-folder-denials.json")],
                {"backend", "file_engine"},
            ),
            ([("D", frontend)], {"frontend"}),
            ([("D", engine)], {"file_engine"}),
            ([("D", infra)], {"infra"}),
            ([("D", backend), ("M", "README.md")], {"backend"}),
            ([("D", frontend), ("M", engine)], {"frontend", "file_engine"}),
            ([("D", engine), ("M", infra)], {"file_engine", "infra"}),
            ([("D", infra), ("M", backend)], {"infra", "backend"}),
            ([("M", frontend)], {"frontend"}),
            ([("D", policy_test)], {policy}),
            ([("D", "scripts/governance/test_verification_plan.py")], {policy}),
            ([("D", ".github/rulesets/branch-rules.json")], {policy}),
            ([("D", runner)], {model}),
            (
                [("D", "docs/verification/models/upload-scan-gate/UploadScanGate.tla")],
                {policy, model},
            ),
            (
                [("D", "docs/verification/upload-scan-gate-conformance.md")],
                {policy, model},
            ),
            ([("D", "README.md")], set()),
            ([("D", policy_test), ("M", "README.md")], {policy}),
            ([("D", runner), ("M", policy_test)], {policy, model}),
        )
        # Model the two changed-files v47.0.6 outputs for these simple globs.
        # An unrelated edit must not hide a deletion in a different group.
        for changes, expected in cases:
            with self.subTest(changes=changes):
                active = set()
                for group in groups:
                    matched = {
                        status
                        for status, path in changes
                        if any(fnmatchcase(path, pattern) for pattern in filters[group])
                    }
                    prefix = "${{ steps.filter.outputs." + group
                    if matched.intersection("ACMR"):
                        active.add(prefix + "_any_changed }}")
                    if matched.intersection("ACMRD"):
                        active.add(prefix + "_any_modified }}")
                selected = {group for group in groups if outputs[group] in active}
                assert selected == expected

    def test_model_ci_filter_matches_planner_and_keeps_job_advisory(self) -> None:
        ci = _load_yaml_mapping(WORKFLOWS / "ci.yml")
        changes = ci["jobs"]["changes"]
        assert (
            changes["outputs"]["verification_model"]
            == "${{ steps.filter.outputs.verification_model_any_modified }}"
        )

        filters = _load_changes_filter_patterns(ci)
        workflow_patterns = set(filters["verification_model"])
        planner_patterns = next(
            rule["patterns"]
            for rule in self.policy["rules"]
            if rule["id"] == "upload-scan-gate-formal-model"
        )
        assert workflow_patterns == set(planner_patterns)

        model_job = ci["jobs"][MODEL_ACTIVITY]
        assert _needs_list(model_job) == ["changes"]
        assert (
            model_job["if"]
            == "${{ needs.changes.outputs.verification_model == 'true' }}"
        )
        assert MODEL_ACTIVITY not in _needs_list(ci["jobs"]["pr-merge-gate"])

    def test_dedicated_model_workflow_runs_weekly_or_manually(self) -> None:
        scheduled = _load_yaml_mapping(WORKFLOWS / MODEL_WORKFLOW)
        triggers = _workflow_triggers(scheduled)
        assert set(triggers.keys()) == {"schedule", "workflow_dispatch"}
        cron_entries = [entry["cron"] for entry in triggers["schedule"]]
        assert cron_entries == ["0 4 * * 1"]

    def test_both_model_jobs_preserve_failure_and_upload_logs(self) -> None:
        for workflow, job_id in (
            ("ci.yml", MODEL_ACTIVITY),
            (MODEL_WORKFLOW, "model-check"),
        ):
            with self.subTest(workflow=workflow):
                doc = _load_yaml_mapping(WORKFLOWS / workflow)
                job = doc["jobs"][job_id]
                assert job["timeout-minutes"] == 5

                steps = job["steps"]
                runner_command = f"bash scripts/verification/run-{MODEL_ACTIVITY}.sh"
                runner_index = next(
                    (
                        i
                        for i, step in enumerate(steps)
                        if runner_command in step.get("run", "")
                    ),
                    None,
                )
                upload_index = next(
                    (
                        i
                        for i, step in enumerate(steps)
                        if str(step.get("uses", "")).startswith(
                            "actions/upload-artifact@"
                        )
                    ),
                    None,
                )
                assert runner_index is not None, "Model runner step is missing"
                assert upload_index is not None, "Model evidence upload step is missing"
                assert runner_index < upload_index

                runner = steps[runner_index]
                assert runner.get("shell") == "bash"
                assert re.search(
                    r"set -euo pipefail\s+"
                    r"bash scripts/verification/run-upload-scan-gate-model\.sh\s+"
                    r'2>&1\s*\|\s*tee\s+"?\$(\{RUNNER_TEMP\}|RUNNER_TEMP)/upload-scan-gate-model\.log"?',
                    runner["run"],
                )

                upload = steps[upload_index]
                assert upload.get("if") == "always()"
                assert (
                    upload["with"]["path"]
                    == "${{ runner.temp }}/upload-scan-gate-model.log"
                )
                assert upload["with"]["retention-days"] == 30

    def test_policy_validation_filter_is_limited_to_policy_inputs(self) -> None:
        ci = _load_yaml_mapping(WORKFLOWS / "ci.yml")
        expected = [
            "docs/verification/**",
            "docs/governance.md",
            "docs/branch-protection-mapping.md",
            "scripts/governance/verification_plan*.py",
            "scripts/governance/test_verification_plan*.py",
            "scripts/governance/verification_evidence.py",
            "scripts/governance/test_verification_evidence.py",
            ".github/pull_request_template.md",
            "scripts/governance/test_branch_rules_policy.py",
            "scripts/governance/pr-merge-gate.sh",
            "scripts/governance/test-pr-merge-gate.sh",
            ".github/rulesets/branch-rules.json",
            ".github/workflows/ci.yml",
            ".github/workflows/ci-pr-validation.yaml",
            ".github/workflows/ci-pr-security-scan.yaml",
            ".github/workflows/codeql.yml",
        ]
        assert sorted(
            _load_changes_filter_patterns(ci)["verification_policy"]
        ) == sorted(expected)

    def test_policy_validation_is_required_via_the_aggregate_gate(self) -> None:
        jobs = _load_yaml_mapping(WORKFLOWS / "ci.yml")["jobs"]
        assert jobs["changes"]["outputs"]["verification_policy"] == (
            "${{ steps.filter.outputs.verification_policy_any_modified }}"
        )

        policy_job_id = "verification-policy-validation"
        policy = jobs[policy_job_id]
        assert _needs_list(policy) == ["changes"]
        assert (
            policy["if"] == "${{ needs.changes.outputs.verification_policy == 'true' }}"
        )
        assert policy["permissions"] == {"contents": "read"}
        assert not policy.get("continue-on-error", False)

        gate = jobs["pr-merge-gate"]
        assert gate["if"] == "${{ always() && github.event_name == 'pull_request' }}"
        assert policy_job_id in _needs_list(gate)
        evaluator = next(
            step
            for step in gate["steps"]
            if step.get("run") == "bash scripts/governance/pr-merge-gate.sh"
        )
        assert (
            evaluator["env"]["CHANGED_VERIFICATION_POLICY"]
            == "${{ needs.changes.outputs.verification_policy }}"
        )
        assert (
            evaluator["env"]["VERIFICATION_POLICY_RESULT"]
            == "${{ needs['verification-policy-validation'].result }}"
        )

    def test_policy_validation_runs_each_check_as_a_required_step(self) -> None:
        jobs = _load_yaml_mapping(WORKFLOWS / "ci.yml")["jobs"]
        steps = jobs["verification-policy-validation"]["steps"]
        for command in (
            "python3 -m json.tool docs/verification/change-mapping.json",
            "python3 -m json.tool .github/rulesets/branch-rules.json",
            "python3 -m unittest scripts/governance/test_branch_rules_policy.py",
            "python3 -m unittest scripts/governance/test_verification_plan.py",
            "python3 -m unittest scripts/governance/test_verification_plan_from_api.py",
            "bash scripts/governance/test-pr-merge-gate.sh",
        ):
            with self.subTest(command=command):
                matching_steps = [
                    step
                    for step in steps
                    if any(
                        line == command or line.startswith(command + " ")
                        for line in _normalized_run_lines(step)
                    )
                ]
                assert len(matching_steps) == 1
                assert "if" not in matching_steps[0]
                assert not matching_steps[0].get("continue-on-error", False)

    def test_renamed_title_context_matches_its_workflow_job_name(self) -> None:
        ruleset = json.loads(
            (ROOT / ".github" / "rulesets" / "branch-rules.json").read_text(
                encoding="utf-8"
            )
        )
        checks = next(
            rule["parameters"]["required_status_checks"]
            for rule in ruleset["rules"]
            if rule["type"] == "required_status_checks"
        )
        title_workflow = _load_yaml_mapping(WORKFLOWS / "ci-pr-validation.yaml")
        assert title_workflow["jobs"]["main"]["name"] in {
            check["context"] for check in checks
        }


if __name__ == "__main__":
    unittest.main(verbosity=2)
