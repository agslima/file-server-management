"""Local workflow tests using the embedded scripts and fake GitHub responses.

Requires Node.js, Bash, and PyYAML (the scripts project's yaml dependency group).
"""

from __future__ import annotations

import json
import os
import stat
import subprocess
import unittest
from pathlib import Path
from tempfile import TemporaryDirectory

import yaml

ROOT = Path(__file__).resolve().parents[1]
ACTION = "./.github/actions/fetch-pr-verification-plan"
BASE, HEAD = "a" * 40, "b" * 40
MARKER = "<!-- fsm-verification-plan-comment -->"
PR_ARGS = {"owner": "example", "repo": "repository", "pull_number": 42}
RENAMED_FILE = {
    "filename": "docs/new name.md",
    "status": "renamed",
    "previous_filename": "docs/old name.md",
}
GITHUB_SCRIPT_RUNNER = """
const fs = require('node:fs');
const { script, revisions, files, comments } = JSON.parse(fs.readFileSync(0, 'utf8'));
const calls = [], outputs = {}, warnings = [];
const record = (name, fn) => async args => {
  calls.push([name, args]);
  return fn?.();
};
const listFiles = () => {};
const listComments = () => {};
const github = {
  rest: {
    pulls: { get: record('get', () => ({ data: revisions.shift() })), listFiles },
    issues: {
      listComments,
      updateComment: record('updateComment'),
      createComment: record('createComment', () => ({ data: { id: 42 } })),
    },
  },
  paginate: (method, args) => {
    if (method === listFiles) return record('listFiles', () => files)(args);
    if (method === listComments) return record('listComments', () => comments)(args);
    throw new Error('Unexpected pagination method');
  },
};
const core = {
  setOutput: (name, value) => { outputs[name] = value; },
  info: () => {},
  warning: message => warnings.push(message),
};
// Match github-script's async function interface; only run checked-in workflow code.
const AsyncFunction = Object.getPrototypeOf(async function () {}).constructor;
(async () => {
  let error = null;
  try {
    await new AsyncFunction('require', 'github', 'core', script)(require, github, core);
  } catch (failure) {
    error = failure.message;
  }
  console.log(JSON.stringify({ calls, outputs, warnings, error }));
})();
"""


def load_yaml(path):
    return yaml.safe_load((ROOT / path).read_text(encoding="utf-8"))


def find_step(steps, **fields):
    return next(step for step in steps if all(step.get(key) == value for key, value in fields.items()))


def revision(**overrides):
    return {
        "base": {"sha": BASE},
        "head": {"sha": HEAD},
        "state": "open",
        "changed_files": 2,
        "additions": 12,
        "deletions": 0,
        **overrides,
    }


class WorkflowTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.action = load_yaml(f"{ACTION}/action.yml")
        cls.action_steps = cls.action["runs"]["steps"]
        cls.comment_job = load_yaml(".github/workflows/pr-comment.yml")["jobs"]["publish-summary"]
        cls.label_job = load_yaml(".github/workflows/pr-labels.yml")["jobs"]["plan-and-reconcile"]

    def setUp(self):
        temp = TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.temp = Path(temp.name)
        self.files_path = self.temp / "pr-files.json"
        self.plan_path = self.temp / "verification-plan.json"
        self.comment_path = self.temp / "pr-comment.md"
        self.env = {
            "PATH": os.environ.get("PATH", os.defpath),
            "PYTHONDONTWRITEBYTECODE": "1",
            "RUNNER_TEMP": str(self.temp),
            "GITHUB_REPOSITORY": "example/repository",
            "PR_NUMBER": "42",
            "BASE_SHA": BASE,
            "EXPECTED_BASE_SHA": BASE,
            "EXPECTED_HEAD_SHA": HEAD,
            "FILES_JSON_PATH": str(self.files_path),
            "PLAN_PATH": str(self.plan_path),
            "COMMENT_PATH": str(self.comment_path),
            "APP_SLUG": "verifier",
        }

    def run_local(self, command, *, stdin=None, **env):
        result = subprocess.run(
            command, input=stdin, capture_output=True, text=True, encoding="utf-8",
            env=self.env | env, cwd=ROOT, timeout=5, check=False,
        )
        self.assertEqual(result.returncode, 0, result.stderr or result.stdout)
        return result.stdout

    def run_github_script(self, step, **fixtures):
        payload = json.dumps({"script": step["with"]["script"], **fixtures})
        return json.loads(self.run_local(["node", "-e", GITHUB_SCRIPT_RUNNER], stdin=payload))

    def read_metadata(self, *, revisions=None, files=None):
        return self.run_github_script(
            find_step(self.action_steps, id="metadata"),
            revisions=[revision(), revision()] if revisions is None else revisions,
            files=[{"filename": "README.md", "status": "modified"}, RENAMED_FILE] if files is None else files,
        )

    def test_both_workflows_pass_event_refs_and_consume_composite_outputs(self):
        for job, consumer_step, expected_outputs in (
            (self.comment_job, "Render concise PR comment", {"PLAN_PATH": "plan-path"}),
            (self.label_job, "Generate deterministic advisory label plan",
             {"PLAN_PATH": "plan-path", "PR_ADDITIONS": "additions", "PR_DELETIONS": "deletions"}),
        ):
            with self.subTest(consumer=consumer_step):
                steps = job["steps"]
                action = find_step(steps, uses=ACTION)
                checkout = next(step for step in steps if step.get("uses", "").startswith("actions/checkout@"))
                consumer = find_step(steps, name=consumer_step)
                self.assertLess(steps.index(checkout), steps.index(action))
                self.assertLess(steps.index(action), steps.index(consumer))
                self.assertEqual(checkout["with"]["ref"], "${{ github.event.pull_request.base.sha }}")
                for name, env_name, event_field in (
                    ("pr-number", "PR_NUMBER", "number"),
                    ("base-sha", "BASE_SHA", "base.sha"),
                    ("expected-head-sha", "EXPECTED_HEAD_SHA", "head.sha"),
                ):
                    self.assertEqual(job["env"][env_name], f"${{{{ github.event.pull_request.{event_field} }}}}")
                    self.assertEqual(action["with"][name], f"${{{{ env.{env_name} }}}}")
                for variable, output in expected_outputs.items():
                    self.assertIn(output, self.action["outputs"])
                    self.assertEqual(consumer["env"][variable], f"${{{{ steps.{action['id']}.outputs.{output} }}}}")

        self.assertEqual(
            {name: output["value"] for name, output in self.action["outputs"].items()},
            {
                "additions": "${{ steps.metadata.outputs.additions }}",
                "deletions": "${{ steps.metadata.outputs.deletions }}",
                "files-json-path": "${{ steps.paths.outputs.files_json_path }}",
                "plan-path": "${{ steps.paths.outputs.plan_path }}",
            },
        )

    def test_resolves_default_and_custom_artifact_paths(self):
        paths = find_step(self.action_steps, id="paths")
        for plan_override in ("", str(self.temp / "custom plan.json")):
            with self.subTest(plan_override=plan_override):
                output = self.temp / "outputs"
                output.write_text("", encoding="utf-8")
                files_override = str(self.temp / "custom files.json") if plan_override else ""
                self.run_local(
                    ["bash", "-c", paths["run"]], INPUT_FILES_PATH=files_override,
                    INPUT_PLAN_PATH=plan_override, GITHUB_OUTPUT=str(output),
                )
                self.assertEqual(
                    dict(line.split("=", 1) for line in output.read_text(encoding="utf-8").splitlines()),
                    {
                        "files_json_path": files_override or str(self.files_path),
                        "plan_path": plan_override or str(self.plan_path),
                    },
                )

    def test_metadata_normalizes_renames_and_feeds_the_label_workflow(self):
        modified = {"filename": "README.md", "status": "modified"}
        result = self.read_metadata(files=[modified | {"patch": "ignored"}, RENAMED_FILE | {"sha": "ignored"}])
        self.assertIsNone(result["error"])
        self.assertEqual(result["outputs"], {"additions": "12", "deletions": "0"})
        self.assertEqual(result["calls"], [
            ["get", PR_ARGS], ["listFiles", PR_ARGS | {"per_page": 100}], ["get", PR_ARGS],
        ])
        self.assertEqual(stat.S_IMODE(self.files_path.stat().st_mode), 0o600)
        self.assertEqual(json.loads(self.files_path.read_text(encoding="utf-8")), [modified, RENAMED_FILE])

        planner = find_step(self.action_steps, name="Generate verification plan from trusted policy and API metadata")
        self.run_local(["bash", "-c", planner["run"]])
        plan = json.loads(self.plan_path.read_text(encoding="utf-8"))
        self.assertEqual((plan["base"], plan["head"]), (BASE, HEAD))
        self.assertEqual((plan["change_count"], plan["path_count"]), (2, 3))

        label_step = find_step(self.label_job["steps"], name="Generate deterministic advisory label plan")
        label_path = self.temp / "label-plan.json"
        self.run_local(
            ["bash", "-c", label_step["run"]],
            LABEL_PLAN_PATH=str(label_path),
            PR_ADDITIONS=result["outputs"]["additions"],
            PR_DELETIONS=result["outputs"]["deletions"],
        )
        labels = json.loads(label_path.read_text(encoding="utf-8"))
        self.assertEqual(labels["source"]["head"], HEAD)
        self.assertIn("size: S", labels["labels"])

    def test_accepts_zero_and_largest_complete_file_count(self):
        for count in (0, 2999):
            with self.subTest(count=count):
                self.files_path.unlink(missing_ok=True)
                files = [{"filename": f"docs/file-{i}.md", "status": "added"} for i in range(count)]
                result = self.read_metadata(revisions=[revision(changed_files=count), revision()], files=files)
                self.assertIsNone(result["error"])
                self.assertEqual(json.loads(self.files_path.read_text(encoding="utf-8")), files)

    def test_rejects_bad_counts_before_listing_files(self):
        for field, invalid_values, error in (
            ("changed_files", (-1, 3000, 1.5, "2", None), "PR file count is invalid"),
            ("additions", (-1, 1.5, "2", None), "invalid PR additions"),
            ("deletions", (-1, 2**53, "2", None), "invalid PR deletions"),
        ):
            for value in invalid_values:
                with self.subTest(field=field, value=value):
                    result = self.read_metadata(revisions=[revision(**{field: value})])
                    self.assertIn(error, result["error"])
                    self.assertEqual(result["calls"], [["get", PR_ARGS]])
                    self.assertFalse(self.files_path.exists())

    def test_rejects_file_lists_that_disagree_with_reported_count(self):
        for files in ([RENAMED_FILE], [RENAMED_FILE] * 3):
            with self.subTest(count=len(files)):
                result = self.read_metadata(files=files)
                self.assertIn("incomplete or truncated", result["error"])
                self.assertFalse(self.files_path.exists())

    def test_rejects_base_or_head_changes_before_and_after_listing(self):
        for ref in ("base", "head"):
            stale = revision(**{ref: {"sha": "c" * 40}})
            for revisions, error, calls in (
                ([stale], "before planning", ["get"]),
                ([revision(), stale], "while reading file metadata", ["get", "listFiles", "get"]),
            ):
                with self.subTest(ref=ref, stage=error):
                    result = self.read_metadata(revisions=revisions)
                    self.assertIn(error, result["error"])
                    self.assertEqual([name for name, _ in result["calls"]], calls)
                    self.assertFalse(self.files_path.exists())

    def test_does_not_overwrite_existing_metadata(self):
        self.files_path.write_text("existing", encoding="utf-8")
        result = self.read_metadata()
        self.assertIn("EEXIST", result["error"])
        self.assertEqual(self.files_path.read_text(encoding="utf-8"), "existing")

    def test_render_uses_real_markdown_lines_and_caps_activities(self):
        render = find_step(self.comment_job["steps"], name="Render concise PR comment")
        plan = {
            "base": BASE, "head": HEAD, "path_count": 2, "change_count": 1,
            "risk_profile": "R3", "minimum_gauntlet_level": "L4",
            "invariant_assessment": "unknown|pending\r\nreview",
            "affected_invariants": [], "unmapped_paths": ["docs/example.md"],
        }
        for count in (0, 8, 10):
            with self.subTest(count=count):
                plan["potentially_affected_invariants"] = ["INV-PATH"] if count else []
                plan["planned_verification"] = [
                    {"label": f"Check {i}|detail\nnext", "id": f"CHECK-{i}", "availability": "available"}
                    for i in range(count)
                ]
                self.plan_path.write_text(json.dumps(plan), encoding="utf-8")
                self.run_local(["bash", "-c", render["run"]])
                body = self.comment_path.read_text(encoding="utf-8")
                lines = body.splitlines()
                self.assertEqual(lines[:2], [MARKER, "## Risk-driven verification plan"])
                self.assertIn(f"- **Base:** `{BASE[:12]}`", lines)
                self.assertIn("- **Invariant assessment:** **unknown\\|pending  review**", lines)
                candidate = "- **Conservative triage candidates (not confirmed impact):** INV-PATH"
                if count:
                    self.assertIn(candidate, lines)
                else:
                    self.assertNotIn("Conservative triage candidates", body)
                self.assertEqual(sum(line.startswith("- Check ") for line in lines), min(count, 8))
                self.assertEqual("additional planned activities" in body, count > 8)
                if count:
                    self.assertIn("- Check 0\\|detail next (`CHECK-0`) — available", lines)
                    self.assertNotIn("`CHECK-8`", body)
                else:
                    self.assertIn("- No activities identified by the current mapping policy.", lines)

    def publish(self, body, comments, revisions=None):
        self.comment_path.write_text(body, encoding="utf-8")
        return self.run_github_script(
            find_step(self.comment_job["steps"], name="Upsert the bot-owned PR comment"),
            revisions=[revision(), revision()] if revisions is None else revisions, comments=comments,
        )

    def test_comment_updates_only_oldest_owned_comment_or_creates_one(self):
        bot = {"type": "Bot", "login": "verifier[bot]"}
        unrelated = [
            {"id": 1, "user": {"type": "User", "login": "verifier[bot]"}, "body": MARKER},
            {"id": 2, "user": {"type": "Bot", "login": "other[bot]"}, "body": MARKER},
            {"id": 3, "user": bot, "body": "Unrelated comment"},
            {"id": 4, "user": bot, "body": None},
        ]
        owned = [{"id": ident, "user": bot, "body": MARKER} for ident in (12, 10)]
        body = f"{MARKER}\nNew summary\n"
        issue_args = {"owner": "example", "repo": "repository", "issue_number": 42}
        for comments, write in (
            (unrelated + owned, ["updateComment", {"owner": "example", "repo": "repository",
                                                   "comment_id": 10, "body": body}]),
            (unrelated, ["createComment", issue_args | {"body": body}]),
        ):
            with self.subTest(write=write[0]):
                result = self.publish(body, comments)
                self.assertIsNone(result["error"])
                self.assertEqual(result["warnings"], [])
                self.assertEqual(result["calls"], [
                    ["get", PR_ARGS], ["listComments", issue_args | {"per_page": 100}], ["get", PR_ARGS], write,
                ])

    def test_comment_write_is_blocked_when_marker_or_pr_state_is_invalid(self):
        result = self.publish("Missing marker", [], revisions=[])
        self.assertIn("missing its stable ownership marker", result["error"])
        self.assertEqual(result["calls"], [])
        for stale in (revision(state="closed"), revision(head={"sha": "c" * 40}), revision(base={"sha": "c" * 40})):
            for revisions, error, calls in (
                ([stale], "before comment publication", ["get"]),
                ([revision(), stale], "during comment lookup", ["get", "listComments", "get"]),
            ):
                with self.subTest(stale=stale, expected_calls=calls):
                    result = self.publish(MARKER, [], revisions=revisions)
                    self.assertIn(error, result["error"])
                    self.assertEqual([name for name, _ in result["calls"]], calls)


if __name__ == "__main__":
    unittest.main()
