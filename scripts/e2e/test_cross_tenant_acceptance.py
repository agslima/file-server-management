"""Offline negative controls for the acceptance harness (no Docker or HTTP)."""

import json
import subprocess
import unittest
from unittest.mock import patch

import cross_tenant_acceptance as harness


class HarnessTests(unittest.TestCase):
    def setUp(self):
        self.fixture = json.loads(harness.FIXTURE.read_text(encoding="utf-8"))
        self.responses = [(403, c["expected_body"]) for c in self.fixture["cases"]]
        self.responses += [
            (401, []),
            (401, []),
            (200, {"taskId": "acme-task"}),
            (200, {"status": "success"}),
            (200, {"taskId": "beta-task"}),
            (200, {"status": "success"}),
        ]

    def run_harness(self, responses, compose):
        with patch.object(harness, "request", side_effect=responses), patch(
            "builtins.print"
        ):
            harness.run_cases(compose, self.fixture, "in-memory-test-secret")

    def test_positive_and_negative_controls(self):
        commands = []
        self.run_harness(self.responses, lambda *args: commands.append(args))
        self.assertEqual(sum(args[-2] == "-d" for args in commands), 2)
        self.assertEqual(sum(args[-3:-1] == ("!", "-e") for args in commands), 10)

    def test_unexpected_success_fails(self):
        self.responses[0] = (200, {"taskId": "unexpected"})
        with self.assertRaisesRegex(RuntimeError, "HTTP 200"):
            self.run_harness(self.responses, lambda *args: None)

    def test_wrong_error_envelope_fails(self):
        self.responses[0] = (403, {"error": {"code": "AUTHZ_DENY"}})
        with self.assertRaisesRegex(RuntimeError, "denial envelope mismatch"):
            self.run_harness(self.responses, lambda *args: None)

    def test_missing_authentication_denial_fails(self):
        self.responses[3] = (403, [])
        with self.assertRaisesRegex(RuntimeError, "missing-token"):
            self.run_harness(self.responses, lambda *args: None)

    def test_failed_storage_check_fails(self):
        def broken(*args):
            raise subprocess.CalledProcessError(1, args)

        with self.assertRaises(subprocess.CalledProcessError):
            self.run_harness(self.responses, broken)

    def test_missing_case_fails(self):
        self.fixture["cases"].pop()
        with self.assertRaisesRegex(RuntimeError, "missing or duplicated"):
            self.run_harness(self.responses, lambda *args: None)


if __name__ == "__main__":
    unittest.main()
