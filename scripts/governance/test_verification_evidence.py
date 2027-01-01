#!/usr/bin/env python3
"""Adversarial controls and wiring checks for Stage 7B."""

from __future__ import annotations

import json
import os
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from typing import Any, ClassVar

import yaml

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts" / "governance"))
from verification_evidence import REQUIREMENTS, build_report, summary  # noqa: E402
from verification_plan import build_plan, load_policy  # noqa: E402

BASE = "a" * 40
HEAD = "b" * 40
MERGE = "c" * 40
CONTEXT: dict[str, Any] = {
    "repository": "agslima/file-server-management",
    "pr": 1,
    "base": BASE,
    "head": HEAD,
    "tested_merge": MERGE,
    "run_id": 2,
    "run_attempt": 1,
    "validator_origin": "trusted_base",
}
LEDGER = (ROOT / "docs/capability-ledger.md").read_text(encoding="utf-8")
INVARIANTS = (ROOT / "docs/verification/invariants.md").read_text(encoding="utf-8")


def record(reviewed_risk: str = "R3") -> dict:
    rows = {
        name: {
            "outcome": "pass",
            "reference": "unit fixture / observed local output",
            "rationale": "relevant case",
            "ci_job": None,
        }
        for name in REQUIREMENTS
    }
    rows["model_analysis"] = {
        "outcome": "justified_na",
        "reference": "",
        "rationale": "no bounded model change",
        "ci_job": None,
    }
    return {
        "schema_version": 1,
        "base": BASE,
        "head": HEAD,
        "reviewed_risk": reviewed_risk,
        "risk_rationale": "reviewed trust boundary; no lower floor requested",
        "invariant_ids": ["INV-AUTHZ"],
        "invariant_triage": "reviewed mapped and candidate domains",
        "claim_ids": ["CL-012"],
        "claim_rationale": "existing authorization claim",
        "review": {
            "roles": "implementer and self reviewer",
            "independent_human": "unavailable",
            "limitations": "single maintainer; independent review pending",
        },
        "assurance": {
            "claim": "denial precedes protected effect",
            "argument": "bounded tests at engine boundary",
            "assumptions": "trusted fixture identity",
            "limitations": "does not prove all adapters",
            "acceptance": "maintainer decision pending",
        },
        "evidence": rows,
    }


def body(data: dict) -> str:
    return "```fsm-assurance\n" + json.dumps(data) + "\n```"


def pr(data: dict | None = None) -> dict:
    return {
        "repository": CONTEXT["repository"],
        "pr": 1,
        "base": BASE,
        "head": HEAD,
        "state": "open",
        "body": body(record() if data is None else data),
    }


class EvidenceTests(unittest.TestCase):
    policy: ClassVar[dict[str, Any]]

    @classmethod
    def setUpClass(cls) -> None:
        cls.policy = load_policy("docs/verification/change-mapping.json")

    def report(
        self,
        *,
        path: str = "file-engine/internal/authz/method_map.go",
        data: dict | None = None,
        metadata: dict | None = None,
        plan: dict | None = None,
        jobs: dict | None = None,
        context: dict | None = None,
    ) -> dict:
        if plan is None:
            plan = build_plan([{"status": "M", "path": path}], self.policy, BASE, HEAD)
        return build_report(
            plan,
            pr(data) if metadata is None else metadata,
            CONTEXT if context is None else context,
            {"pr-merge-gate": {"result": "success"}} if jobs is None else jobs,
            LEDGER,
            INVARIANTS,
        )

    def test_complete_r3_record_does_not_verify_truth_or_merge(self) -> None:
        result = self.report()
        self.assertEqual(result["outcome"], "pass")
        self.assertEqual(result["effective_risk"], "R3")
        self.assertEqual(result["minimum_gauntlet_level"], "L4")
        self.assertEqual(result["merge_gate_effect"], "none")
        self.assertFalse(
            result["requirements"]["implementation_conformance"][
                "manual_claim_verified"
            ]
        )

    def test_semantic_escalation_and_planner_floor(self) -> None:
        high = self.report(path="docs/setup.md", data=record("R3"))
        self.assertEqual(high["effective_risk"], "R3")
        self.assertEqual(high["outcome"], "pass")
        lowered = self.report(data=record("R0"))
        self.assertTrue(lowered["triage"]["planner_floor_retained"])
        self.assertEqual(lowered["effective_risk"], "R3")

    def test_effective_risk_exhaustive_profile_pairs(self) -> None:
        paths = {
            "R0": "docs/setup.md",
            "R1": "docs/capability-ledger.md",
            "R2": "docs/verification/risk-profiles.md",
            "R3": "file-engine/internal/authz/method_map.go",
        }
        for planned, path in paths.items():
            for reviewed in paths:
                with self.subTest(planned=planned, reviewed=reviewed):
                    result = self.report(path=path, data=record(reviewed))
                    self.assertEqual(result["planner_risk"], planned)
                    self.assertEqual(result["effective_risk"], max(planned, reviewed))
                    self.assertEqual(
                        result["minimum_gauntlet_level"],
                        "L" + str(int(max(planned, reviewed)[1]) + 1),
                    )

    def test_each_new_policy_path_maps_without_unmapped_fallback(self) -> None:
        for path in (
            "docs/verification/risk-to-evidence.md",
            "scripts/governance/verification_evidence.py",
            "scripts/governance/test_verification_evidence.py",
            ".github/pull_request_template.md",
        ):
            plan = build_plan([{"status": "D", "path": path}], self.policy, BASE, HEAD)
            self.assertEqual(plan["risk_profile"], "R3")
            self.assertEqual(plan["unmapped_paths"], [])
            self.assertIn(
                "risk-to-evidence-policy",
                plan["classified_paths"][0]["matched_rule_ids"],
            )

    def test_aggregate_gate_is_not_scoped_evidence(self) -> None:
        data = record()
        data["evidence"]["implementation_conformance"]["ci_job"] = "pr-merge-gate"
        self.assertEqual(self.report(data=data)["outcome"], "inconclusive")

    def test_invalid_utf8_body_remains_inconclusive(self) -> None:
        result = self.report(metadata=pr() | {"body": "\ud800"})
        self.assertEqual(result["outcome"], "inconclusive")

    def test_candidate_bootstrap_marked_and_missing_record_requirements_visible(
        self,
    ) -> None:
        result = self.report(
            context=CONTEXT | {"validator_origin": "candidate_bootstrap"}
        )
        self.assertIn("candidate_bootstrap", summary(result))
        self.assertEqual(result["context"]["validator_origin"], "candidate_bootstrap")
        missing = self.report(metadata=pr() | {"body": ""})
        self.assertEqual(
            set(x["id"] for x in missing["required_evidence"]), set(REQUIREMENTS)
        )
        self.assertFalse(missing["classification_valid"])

    def test_unknown_candidate_does_not_become_confirmed(self) -> None:
        result = self.report(path="unknown/new-path", data=record("R0"))
        self.assertEqual(result["effective_risk"], "R3")
        self.assertEqual(len(result["triage"]["candidate_invariant_ids"]), 6)
        self.assertEqual(result["triage"]["reviewed_invariant_ids"], ["INV-AUTHZ"])

    def test_low_risk_outside_pilot_not_waiver_of_normal_gate(self) -> None:
        result = self.report(path="docs/setup.md", data=record("R0"))
        self.assertEqual(result["scope"], "outside_R3_pilot")
        self.assertEqual(result["outcome"], "justified_na")
        self.assertEqual(result["requirements"], {})
        failed = self.report(
            path="docs/setup.md",
            data=record("R0"),
            jobs={"pr-merge-gate": {"result": "failure"}},
        )
        self.assertEqual(failed["outcome"], "fail")

    def test_missing_and_invalid_metadata_inconclusive(self) -> None:
        for metadata in (
            pr() | {"body": ""},
            pr() | {"body": body(record()) * 2},
            pr() | {"body": "```fsm-assurance\n{invalid}\n```"},
            pr() | {"head": "d" * 40},
            pr() | {"base": "d" * 40},
            pr() | {"pr": 2},
            pr() | {"state": "closed"},
            pr() | {"body": "x" * 65537},
        ):
            with self.subTest(metadata=str(metadata)[:100]):
                result = self.report(metadata=metadata)
                self.assertEqual(result["outcome"], "inconclusive")
                self.assertFalse(result["classification_valid"])
                self.assertEqual(result["effective_risk"], "R3")

    def test_duplicate_json_key_rejected(self) -> None:
        value = body(record()).replace(
            '"schema_version": 1', '"schema_version": 1, "schema_version": 1'
        )
        self.assertEqual(
            self.report(metadata=pr() | {"body": value})["outcome"], "inconclusive"
        )

    def test_stale_record_and_plan_invalid(self) -> None:
        for key in ("base", "head"):
            data = record()
            data[key] = "d" * 40
            self.assertEqual(self.report(data=data)["outcome"], "inconclusive")
        plan = build_plan(
            [{"status": "M", "path": "docs/setup.md"}], self.policy, BASE, HEAD
        )
        for mutations in (
            {"head": "d" * 40},
            {"base": "d" * 40},
            {"risk_profile": "R9"},
            {"minimum_gauntlet_level": "L4"},
            {"merge_gate_effect": "required"},
        ):
            with self.subTest(mutations=mutations):
                self.assertEqual(
                    self.report(plan=plan | mutations)["outcome"], "inconclusive"
                )

    def test_corrupt_plan_cannot_lower_critical_path_risk(self) -> None:
        plan = build_plan(
            [{"status": "M", "path": "file-engine/internal/authz/method_map.go"}],
            self.policy,
            BASE,
            HEAD,
        )
        for altered in (
            plan | {"risk_profile": "R0", "minimum_gauntlet_level": "L1"},
            plan | {"path_count": 0},
            plan | {"affected_invariants": []},
            plan | {"classified_paths": None},
            plan | {"classified_paths": [plan["classified_paths"][0] | {"path": None}]},
        ):
            result = self.report(plan=altered, data=record("R0"))
            self.assertEqual(result["outcome"], "inconclusive")
            self.assertEqual(result["effective_risk"], "R3")

    def test_malformed_ids_and_reviewed_risk(self) -> None:
        overrides: dict[str, Any]
        for overrides in (
            {"claim_ids": ["CL-999"]},
            {"claim_ids": ["CL-012", "CL-012"]},
            {"invariant_ids": ["INV-NOTREAL"]},
            {"reviewed_risk": []},
            {"risk_rationale": "   "},
            {"invariant_triage": ""},
        ):
            self.assertEqual(
                self.report(data=record() | overrides)["outcome"], "inconclusive"
            )

    def test_mandatory_gate_cannot_be_overridden_by_manual_passes(self) -> None:
        for state in ("failure", "cancelled", "skipped"):
            expected = "fail" if state == "failure" else "inconclusive"
            self.assertEqual(
                self.report(jobs={"pr-merge-gate": {"result": state}})["outcome"],
                expected,
            )
        self.assertEqual(self.report(jobs={})["outcome"], "inconclusive")

    def test_advisory_failure_is_not_universal_gate(self) -> None:
        result = self.report(
            jobs={
                "pr-merge-gate": {"result": "success"},
                "upload-scan-gate-model": {"result": "failure"},
            },
        )
        self.assertEqual(result["outcome"], "pass")
        self.assertEqual(
            result["observed_ci_jobs"]["upload-scan-gate-model"], "failure"
        )

    def test_cited_job_does_not_pass_on_skip_cancel_fail_or_absence(self) -> None:
        data = record()
        data["evidence"]["behavioral_acceptance"]["ci_job"] = "cl020-e2e"
        for state in ("success", "failure", "cancelled", "skipped", None):
            jobs = {"pr-merge-gate": {"result": "success"}}
            if state:
                jobs["cl020-e2e"] = {"result": state}
            expected = (
                "pass"
                if state == "success"
                else "fail" if state == "failure" else "inconclusive"
            )
            self.assertEqual(self.report(data=data, jobs=jobs)["outcome"], expected)

    def test_manual_fail_and_inconclusive_remain_nonpassing(self) -> None:
        for state in ("fail", "inconclusive"):
            data = record()
            data["evidence"]["adversarial_testing"]["outcome"] = state
            self.assertEqual(self.report(data=data)["outcome"], state)

    def test_required_review_and_assurance_cannot_be_na(self) -> None:
        for name in ("adversarial_review", "invariant_assurance"):
            data = record()
            data["evidence"][name].update(outcome="justified_na", reference="")
            self.assertEqual(self.report(data=data)["outcome"], "inconclusive")

    def test_pass_requires_reference_and_na_requires_rationale(self) -> None:
        for name, update in (
            ("behavioral_acceptance", {"reference": " "}),
            ("model_analysis", {"rationale": " "}),
        ):
            data = record()
            data["evidence"][name].update(update)
            self.assertEqual(self.report(data=data)["outcome"], "inconclusive")

    def test_model_pass_cannot_substitute_for_conformance(self) -> None:
        data = record()
        data["evidence"]["implementation_conformance"][
            "ci_job"
        ] = "upload-scan-gate-model"
        result = self.report(
            data=data,
            jobs={
                "pr-merge-gate": {"result": "success"},
                "upload-scan-gate-model": {"result": "success"},
            },
        )
        self.assertEqual(result["outcome"], "inconclusive")
        data["evidence"]["implementation_conformance"]["ci_job"] = None
        data["evidence"]["model_analysis"].update(
            outcome="pass",
            reference="bounded model log",
            ci_job="upload-scan-gate-model",
        )
        self.assertEqual(
            self.report(data=data, jobs={"pr-merge-gate": {"result": "success"}})[
                "outcome"
            ],
            "inconclusive",
        )

    def test_no_untrusted_markdown_in_summary(self) -> None:
        data = record()
        data["risk_rationale"] = "<script>test</script>\n::warning::inject"
        result = self.report(data=data)
        self.assertEqual(result["outcome"], "pass")
        self.assertNotIn("<script>", summary(result))
        self.assertNotIn("::warning::", summary(result))

    def test_incomplete_evidence_and_missing_assurance(self) -> None:
        data = record()
        del data["evidence"]["model_analysis"]
        self.assertEqual(self.report(data=data)["outcome"], "inconclusive")
        data = record()
        data["assurance"]["assumptions"] = ""
        self.assertEqual(self.report(data=data)["outcome"], "inconclusive")

    def test_job_id_contract_and_observed_results(self) -> None:
        data = record()
        row = data["evidence"]["behavioral_acceptance"]
        row["ci_job"] = "test_one-2"
        jobs = {"pr-merge-gate": {"result": "success"}}
        self.assertEqual(self.report(data=data, jobs=jobs)["outcome"], "inconclusive")
        for actual, expected in (
            ("success", "pass"),
            ("failure", "fail"),
            ("skipped", "inconclusive"),
        ):
            jobs[row["ci_job"]] = {"result": actual}
            self.assertEqual(self.report(data=data, jobs=jobs)["outcome"], expected)
        for bad in ("bad job", "id/other", "1job", "name\n"):
            row["ci_job"] = bad
            invalid = self.report(data=data, jobs=jobs)
            self.assertEqual(invalid["outcome"], "inconclusive")
            self.assertIn(
                "behavioral_acceptance: invalid evidence job ID", invalid["diagnostics"]
            )
            self.assertFalse(
                self.report(jobs=jobs | {bad: {"result": "success"}})[
                    "classification_valid"
                ]
            )

    def test_reporter_fixed_io_contract(self) -> None:
        script = ROOT / "scripts/governance/verification_evidence.py"
        plan = build_plan(
            [{"status": "M", "path": "file-engine/internal/authz/method_map.go"}],
            self.policy,
            BASE,
            HEAD,
        )
        data = record()
        data["risk_rationale"] = "Revisão de segurança"
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp).resolve()
            run = root / "run"
            docs = run / "risk-evidence-base/docs"
            (docs / "verification").mkdir(parents=True)
            ledger = docs / "capability-ledger.md"
            catalog = docs / "verification/invariants.md"
            ledger.write_text(LEDGER, encoding="utf-8")
            catalog.write_text(INVARIANTS, encoding="utf-8")
            inputs = {
                "plan": plan,
                "context": CONTEXT,
                "pr": pr(data),
                "needs": {"pr-merge-gate": {"result": "success"}},
            }
            files = [run / f"risk-evidence-{key}.json" for key in inputs]
            for path, value in zip(files, inputs.values(), strict=True):
                path.write_text(json.dumps(value), encoding="utf-8")
            out = run / "risk-evidence-report.json"
            md = run / "risk-evidence-report.md"
            other = root / "other"
            other.write_text("untouched", encoding="utf-8")

            def invoke(*args: str, expected: int = 2, cwd: Path = run) -> None:
                proc = subprocess.run(
                    [sys.executable, "-Es", str(script), *args],
                    cwd=cwd,
                    env=dict(os.environ, RUNNER_TEMP=str(run)),
                    capture_output=True,
                    text=True,
                    timeout=10,
                    check=False,
                )
                self.assertEqual(proc.returncode, expected, proc.stderr)
                self.assertEqual(other.read_text(encoding="utf-8"), "untouched")

            invoke(cwd=root)
            self.assertFalse((root / out.name).exists() or (root / md.name).exists())
            for path in files:
                with self.subTest(missing=path.name):
                    backup = path.read_bytes()
                    path.unlink()
                    invoke()
                    path.write_bytes(b"{")
                    invoke()
                    path.write_bytes(backup)
                    self.assertFalse(md.exists() or out.exists())
            for flag in (*inputs, "ledger", "invariants", "output", "summary"):
                with self.subTest(flag=flag):
                    invoke("--" + flag, "../other")
                    invoke("--" + flag, str(other))
            self.assertFalse(md.exists() or out.exists())
            # The targets contain valid inputs, so following the link would pass.
            for path in [
                *files,
                ledger,
                catalog,
                docs / "verification",
                docs,
                docs.parent,
            ]:
                with self.subTest(path=path.name):
                    saved = root / "saved"
                    path.rename(saved)
                    path.symlink_to(saved)
                    invoke()
                    path.unlink()
                    saved.rename(path)
                    self.assertFalse(out.exists() or md.exists())
            alias = root / "alias"
            os.link(ledger, alias)
            invoke()
            alias.unlink()
            ledger.rename(alias)
            os.mkfifo(ledger)
            invoke()
            ledger.unlink()
            alias.rename(ledger)
            for target in (md, out):
                for kind in ("symlink", "hardlink", "existing"):
                    with self.subTest(target=target.name, kind=kind):
                        if kind == "symlink":
                            target.symlink_to(other)
                        elif kind == "hardlink":
                            os.link(other, target)
                        else:
                            target.write_text("untouched", encoding="utf-8")
                        invoke()
                        self.assertEqual(
                            target.read_text(encoding="utf-8"), "untouched"
                        )
                        md.unlink(missing_ok=True)
                        out.unlink(missing_ok=True)
            invoke(expected=0)
            raw = out.read_text(encoding="utf-8")
            self.assertIn(data["risk_rationale"], raw)
            self.assertEqual(json.loads(raw)["outcome"], "pass")
            self.assertNotIn(data["risk_rationale"], md.read_text(encoding="utf-8"))
            md.unlink()
            out.unlink()
            data["risk_rationale"] = "\ud800"  # Escaped inside the nested JSON block.
            (run / "risk-evidence-pr.json").write_text(
                json.dumps(pr(data)), encoding="utf-8"
            )
            invoke(expected=0)
            self.assertEqual(
                json.loads(out.read_text(encoding="utf-8"))["outcome"], "inconclusive"
            )

    def test_synthetic_workflow_uses_base_and_never_trusts_stale_metadata(self) -> None:
        ci = yaml.safe_load(
            (ROOT / ".github/workflows/ci.yml").read_text(encoding="utf-8")
        )
        job = ci["jobs"]["risk-evidence-report"]
        step = next(
            s["run"]
            for s in job["steps"]
            if s.get("name")
            == "Classify trusted base policy and assess observed CI conclusions"
        )
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp).resolve()
            repo = root / "repo"
            repo.mkdir()

            def git(*args: str) -> str:
                return subprocess.check_output(
                    [
                        "git",
                        "-c",
                        "commit.gpgsign=false",
                        "-c",
                        "user.name=Verification Fixture",
                        "-c",
                        "user.email=verification@example.invalid",
                        *args,
                    ],
                    cwd=repo,
                    stderr=subprocess.STDOUT,
                    text=True,
                ).strip()

            git("init", "-q", "-b", "main")
            for name in (
                "scripts/governance/verification_plan.py",
                "docs/verification/change-mapping.json",
                "docs/verification/invariants.md",
                "docs/capability-ledger.md",
            ):
                dest = repo / name
                dest.parent.mkdir(parents=True, exist_ok=True)
                shutil.copyfile(ROOT / name, dest)
            git("add", ".")
            git("commit", "-qm", "base without validator")
            base = git("rev-parse", "HEAD")
            validator = repo / "scripts/governance/verification_evidence.py"
            shutil.copyfile(
                ROOT / "scripts/governance/verification_evidence.py", validator
            )
            git("add", ".")
            git("commit", "-qm", "candidate validator")
            head = git("rev-parse", "HEAD")

            def merge(base_sha: str, head_sha: str) -> str:
                git("checkout", "--detach", base_sha)
                git("merge", "--no-ff", head_sha, "-m", "synthetic merge")
                return git("rev-parse", "HEAD")

            def exercise(
                label: str,
                base_sha: str,
                head_sha: str,
                merged: str,
                stale: bool = False,
            ) -> dict:
                run = root / label
                run.mkdir()
                data = record()
                data.update(base=base_sha, head=head_sha)
                metadata = pr(data) | {
                    "base": base_sha,
                    "head": "d" * 40 if stale else head_sha,
                }
                (run / "risk-evidence-pr.json").write_text(
                    json.dumps(metadata), encoding="utf-8"
                )
                needs = {
                    k: {"result": "success" if k == "pr-merge-gate" else "skipped"}
                    for k in job["needs"]
                }
                env: dict[str, str] = dict(
                    os.environ,
                    RUNNER_TEMP=str(run),
                    GITHUB_STEP_SUMMARY=str(run / "step-summary.md"),
                    GITHUB_REPOSITORY=CONTEXT["repository"],
                    GITHUB_RUN_ID="2",
                    GITHUB_RUN_ATTEMPT="1",
                    GITHUB_WORKSPACE=str(repo),
                    GITHUB_SHA=merged,
                    PR_BASE=base_sha,
                    PR_HEAD=head_sha,
                    PR_NUMBER="1",
                    CI_NEEDS=json.dumps(needs),
                )
                result = subprocess.run(
                    ["bash", "-c", step],
                    cwd=repo,
                    env=env,
                    capture_output=True,
                    text=True,
                    check=False,
                )
                self.assertEqual(result.returncode, 0, result.stderr)
                report = json.loads(
                    (run / "risk-evidence-report.json").read_text(encoding="utf-8")
                )
                self.assertEqual(report["context"]["tested_merge"], merged)
                self.assertEqual(report["outcome"], "inconclusive" if stale else "pass")
                return report

            bootstrap = exercise("bootstrap", base, head, merge(base, head))
            self.assertEqual(
                bootstrap["context"]["validator_origin"], "candidate_bootstrap"
            )
            git("checkout", "--detach", head)
            # The candidate validator would fail if executed; the candidate mapping
            # cannot produce a valid plan. The base versions must be used instead.
            validator.write_text("raise SystemExit(99)\n", encoding="utf-8")
            (repo / "docs/verification/change-mapping.json").write_text(
                "{}\n", encoding="utf-8"
            )
            git("add", ".")
            git("commit", "-qm", "adversarial head")
            bad_head = git("rev-parse", "HEAD")
            merged = merge(head, bad_head)
            observed = exercise("trusted", head, bad_head, merged)
            self.assertEqual(observed["context"]["validator_origin"], "trusted_base")
            self.assertEqual(observed["planner_risk"], "R3")
            self.assertFalse(
                exercise("stale", head, bad_head, merged, stale=True)[
                    "classification_valid"
                ]
            )

    def test_report_only_workflow_wiring(self) -> None:
        ci = yaml.safe_load(
            (ROOT / ".github/workflows/ci.yml").read_text(encoding="utf-8")
        )
        jobs = ci["jobs"]
        report = jobs["risk-evidence-report"]
        self.assertNotIn("risk-evidence-report", jobs["pr-merge-gate"]["needs"])
        self.assertNotIn("risk-evidence-report", jobs["pre-e2e-gate"]["needs"])
        self.assertEqual(
            set(report["needs"]),
            set(jobs["pr-merge-gate"]["needs"])
            | {"pr-merge-gate", "coverage-php", "upload-scan-gate-model"},
        )
        producer = next(s["run"] for s in report["steps"] if "run" in s)
        self.assertIn("python3 -I - <<'PYTHON'", producer)
        self.assertIn('python3 -Es "$validator")', producer)
        self.assertEqual(report["steps"][-1]["if"], "success()")
        self.assertEqual(
            report["permissions"], {"contents": "read", "pull-requests": "read"}
        )
        self.assertEqual(
            report["if"], "${{ always() && github.event_name == 'pull_request' }}"
        )
        self.assertIn(
            "persist-credentials: false",
            (ROOT / ".github/workflows/ci.yml").read_text(),
        )
        gate = (ROOT / "scripts/governance/pr-merge-gate.sh").read_text(
            encoding="utf-8"
        )
        self.assertNotIn("risk-evidence-report", gate)
        manifest = json.loads((ROOT / ".github/rulesets/branch-rules.json").read_text())
        required = next(
            x for x in manifest["rules"] if x["type"] == "required_status_checks"
        )
        self.assertNotIn(
            "Risk-to-Evidence Report (advisory)",
            [x["context"] for x in required["parameters"]["required_status_checks"]],
        )


if __name__ == "__main__":
    unittest.main(verbosity=2)
