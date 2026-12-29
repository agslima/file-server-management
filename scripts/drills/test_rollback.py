"""Offline only. No Kubernetes credentials, images or network required."""

import hashlib
import itertools
import json
import os
import sys
import unittest
from unittest.mock import call, patch

import rollback as drill

FALLBACK = "registry.test/engine@sha256:" + "a" * 64
CANDIDATE = "registry.test/engine@sha256:" + "b" * 64
ENV = dict(
    EXPECTED_NAMESPACE_UID="scope",
    EXPECTED_CONTEXT="kind-local",
    K8S_NAMESPACE="test-namespace",
    FALLBACK_IMAGE=FALLBACK,
    CANDIDATE_IMAGE=CANDIDATE,
)


class DrillTests(unittest.TestCase):
    def setUp(self):
        self.rev = 4
        self.calls = []
        self.label = "true"
        self.bad_digest = False
        for mock in (
            patch.dict(os.environ, ENV, clear=True),
            patch.object(sys, "argv", ["drill"]),
            patch.object(drill, "output", self.kubectl),
            patch.object(drill, "record"),
        ):
            mock.start()
            self.addCleanup(mock.stop)

    def kubectl(self, *args):
        if args == ("kubectl", "config", "current-context"):
            return "kind-local"
        self.assertEqual(
            args[:3], ("kubectl", "--context=kind-local", "--namespace=test-namespace")
        )
        action = args[3:]
        self.calls.append(action)
        image = CANDIDATE if self.rev == 5 else FALLBACK
        meta = dict(
            uid="engine",
            annotations={"deployment.kubernetes.io/revision": str(self.rev)},
            resourceVersion="17",
        )
        if action[:2] == ("get", "namespace"):
            return json.dumps(
                dict(
                    metadata=dict(
                        name="test-namespace",
                        uid="scope",
                        labels={"fsm-rollback-drill": self.label},
                    )
                )
            )
        if action[:2] == ("get", "deployment/file-engine"):
            template = dict(
                spec=dict(containers=[dict(name="file-engine", image=image)])
            )
            return json.dumps(
                dict(
                    metadata=meta,
                    spec=dict(
                        replicas=1, strategy=dict(type="Recreate"), template=template
                    ),
                )
            )
        if action[:2] == ("get", "pods"):
            owner = dict(controller=True, kind="ReplicaSet", uid="rs", name="test")
            status = dict(
                name="file-engine",
                ready=True,
                imageID="wrong" if self.bad_digest else image,
            )
            pod = dict(
                metadata=dict(uid=str(self.rev), ownerReferences=[owner]),
                status=dict(containerStatuses=[status]),
            )
            return json.dumps(dict(items=[pod]))
        if action[:2] == ("get", "rs/test"):
            meta.update(uid="rs", ownerReferences=[dict(controller=True, uid="engine")])
            return json.dumps(dict(metadata=meta))
        if action[0] == "patch":
            self.assertEqual(json.loads(action[-1])[-1]["value"], CANDIDATE)
            self.rev += 1
        elif action[:2] == ("rollout", "undo"):
            self.assertEqual(action[-1], "--to-revision=4")
            self.rev += 1
        else:
            self.assertEqual(action[:2], ("rollout", "status"))
        return ""

    def test_refuse_before_mutation(self):
        for key, value in [
            ("K8S_NAMESPACE", name)
            for name in (
                "",
                "file-platform",
                "default",
                "kube-system",
                "prod",
                "fsm-prod",
                "test-prod",
                "fsm-live",
                "../bad",
            )
        ] + [
            ("EXPECTED_NAMESPACE_UID", "other"),
            ("EXPECTED_CONTEXT", "foreign"),
            ("CANDIDATE_IMAGE", "engine:latest"),
            ("FALLBACK_IMAGE", CANDIDATE),
        ]:
            with self.subTest(value=value), patch.dict(os.environ, {key: value}):
                with self.assertRaises(RuntimeError):
                    drill.main()
        self.label = "false"
        with self.assertRaises(RuntimeError):
            drill.main()
        self.label = "true"
        self.bad_digest = True
        with self.assertRaises(RuntimeError):
            drill.main()
        self.assertEqual(self.rev, 4)

    def test_pinned_undo(self):
        drill.main()
        self.assertEqual(self.rev, 6)
        drill.record.assert_called_with("revision-only")

    def test_no_undo_on_drift(self):
        real = drill.ready

        for change in ("revision", "pod", "uid", "spec"):
            self.rev = 4
            seen = 0

            def drift(*args):
                nonlocal seen
                obj, pod = real(*args)
                seen += 1
                if seen == 3:
                    if change == "revision":
                        obj["metadata"]["annotations"][
                            "deployment.kubernetes.io/revision"
                        ] = "6"
                    elif change == "pod":
                        pod["uid"] = "replacement"
                    elif change == "uid":
                        obj["metadata"]["uid"] = "replacement"
                    else:
                        obj["spec"]["paused"] = True
                return obj, pod

            with self.subTest(change=change), patch.object(
                drill, "ready", drift
            ), self.assertRaises(RuntimeError):
                drill.main()
            self.assertFalse(any(c[:2] == ("rollout", "undo") for c in self.calls))

    def test_namespace_identity_is_rechecked_before_each_mutation(self):
        for drift_at, expected_revision in ((2, 4), (3, 5)):
            with self.subTest(drift_at=drift_at):
                self.rev = 4
                self.calls.clear()
                reads = 0

                def replaced_namespace(*args):
                    nonlocal reads
                    result = self.kubectl(*args)
                    if args[3:5] == ("get", "namespace"):
                        reads += 1
                        if reads == drift_at:
                            obj = json.loads(result)
                            obj["metadata"]["uid"] = "replacement"
                            return json.dumps(obj)
                    return result

                with patch.object(drill, "output", side_effect=replaced_namespace):
                    with self.assertRaisesRegex(RuntimeError, "namespace not isolated"):
                        drill.main()
                self.assertEqual(self.rev, expected_revision)
                self.assertFalse(any(c[:2] == ("rollout", "undo") for c in self.calls))
                self.assertNotIn(
                    call("revision-only"), drill.record.call_args_list
                )

    def test_ready_rejects_foreign_or_stale_replica_set(self):
        for field, value in (
            ("uid", "replacement-rs"),
            ("ownerReferences", [dict(controller=True, uid="other-deployment")]),
            ("annotations", {"deployment.kubernetes.io/revision": "3"}),
        ):
            with self.subTest(field=field):
                def replica_set(*args):
                    result = self.kubectl(*args)
                    if args[3:5] == ("get", "rs/test"):
                        obj = json.loads(result)
                        obj["metadata"][field] = value
                        return json.dumps(obj)
                    return result

                with patch.object(drill, "output", side_effect=replica_set):
                    with self.assertRaisesRegex(RuntimeError, "foreign replica"):
                        drill.main()
                self.assertEqual(self.rev, 4)

    def test_rollback_rejects_partial_template_restoration(self):
        def change_restored_template(*args):
            result = self.kubectl(*args)
            if self.rev == 6 and args[3:5] == ("get", "deployment/file-engine"):
                obj = json.loads(result)
                obj["spec"]["template"]["spec"]["containers"][0]["args"] = ["changed"]
                return json.dumps(obj)
            return result

        with patch.object(drill, "output", side_effect=change_restored_template):
            with self.assertRaisesRegex(RuntimeError, "original template not restored"):
                drill.main()
        self.assertEqual(self.rev, 6)
        self.assertNotIn(call("revision-only"), drill.record.call_args_list)

    def test_denial_requires_scan_gate_and_absence(self):
        session = json.dumps(dict(upload_id="upl_" + "0" * 32))
        error = json.dumps(
            dict(
                error=dict(
                    reason="complete_failed", message="malware scan gate blocked commit"
                )
            )
        )
        for status, body, download in [
            (403, error, 200),
            (403, "{}", 404),
            (500, error, 404),
            (403, error, 404),
        ]:
            replies = [(200, session), (202, b""), (status, body), (download, b"")]
            with patch.object(drill, "request", side_effect=replies), patch.object(
                drill, "checkpoint"
            ) as check:
                if (status, body, download) == (403, error, 404):
                    drill.upload(1, "unavailable", b"x")
                    check.assert_called_once()
                else:
                    with self.assertRaises((RuntimeError, KeyError)):
                        drill.upload(1, "unavailable", b"x")

    def test_receipt_identity_and_bytes(self):
        body = dict(
            upload_id="id",
            path="/p",
            stage_path="/quarantine/acme/upl_a",
            checksum=hashlib.sha256(b"x").hexdigest(),
            scan_status="clean",
            status="completed",
        )
        proof = ("uploads/id:complete", "key", "/p", b"x", list(body.values()))
        for field in list(body) + ["bytes", None]:
            changed = dict(body)
            if field:
                changed[field] = (
                    "/quarantine/acme/upl_b" if field == "stage_path" else "different"
                )
            replies = [
                (200, json.dumps(changed)),
                (200, b"bad" if field == "bytes" else b"x"),
            ]
            with patch.object(drill, "request", side_effect=replies):
                if field:
                    with self.assertRaises(RuntimeError):
                        drill.verify(1, proof)
                else:
                    self.assertEqual(drill.verify(1, proof), proof)

    def test_bounded_acceptance(self):
        # Enumerate missing evidence at each phase and each allow/deny outcome.
        accepted = 0
        for outcomes in itertools.product((False, True), repeat=7):
            with (
                patch.object(
                    drill,
                    "request",
                    side_effect=[
                        (404 if passed else 200, b"") for passed in outcomes[:3]
                    ],
                ),
                patch.object(
                    drill, "verify", side_effect=None if outcomes[3] else RuntimeError()
                ),
                patch.object(
                    drill,
                    "checkpoint",
                    side_effect=None if outcomes[4] else RuntimeError(),
                ),
                patch.object(
                    drill,
                    "upload",
                    side_effect=lambda _, case, data: drill.require(
                        outcomes[5 if case == "clean" else 6], case
                    ),
                ),
            ):
                try:
                    drill.matrix(1, b"fixture", ("route", "key"))
                except RuntimeError:
                    self.assertFalse(all(outcomes))
                else:
                    self.assertTrue(all(outcomes))
                    accepted += 1
        self.assertEqual(accepted, 1)


if __name__ == "__main__":
    unittest.main(verbosity=2)
