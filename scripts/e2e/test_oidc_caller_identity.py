"""Offline request-boundary regression tests for the disposable OIDC harness."""

# Keep these tests runnable with the standard library, like the adjacent harness tests.
# ruff: noqa: PT009, PT027

import io
import json
import unittest
from unittest.mock import patch

import oidc_caller_identity as harness

BACKEND = "http://localhost:8081"
UPLOAD_ID = "upl_" + "a" * 32


def reply(status, body):
    response = io.BytesIO(json.dumps(body).encode())
    response.status = status
    return response


class UploadURLTests(unittest.TestCase):
    def test_rejects_response_ids_before_sending_chunk(self):
        for upload_id in (
            "../folders",
            "../../login?ignored=",
            "%2e%2e%2ffolders",
            "%252e%252e%252ffolders",
            "//example.invalid/path",
            "https://example.invalid/path",
            "..\\folders",
            UPLOAD_ID + "/../folders",
            UPLOAD_ID + "?other=1",
            UPLOAD_ID + "#fragment",
            UPLOAD_ID + "\n",
            "",
            "upl_" + "a" * 31,
            "upl_" + "g" * 32,
            None,
            42,
            [],
            {},
        ):
            with (
                self.subTest(upload_id=upload_id),
                patch.object(
                    harness.urllib.request,
                    "urlopen",
                    return_value=reply(200, {"upload_id": upload_id}),
                ) as send,
                patch.object(harness, "run") as run,
            ):
                with self.assertRaisesRegex(RuntimeError, "invalid upload_id"):
                    harness.check_tls_upload_chunks(BACKEND, "fixture-token")
                self.assertEqual(send.call_count, 1)
                self.assertEqual(
                    send.call_args.args[0].full_url, BACKEND + "/uploads/initiate"
                )
                run.assert_not_called()

    def test_rejects_missing_response_id(self):
        with patch.object(
            harness.urllib.request, "urlopen", return_value=reply(200, {})
        ) as send:
            with self.assertRaisesRegex(RuntimeError, "invalid upload_id"):
                harness.check_tls_upload_chunks(BACKEND, "fixture-token")
            self.assertEqual(send.call_count, 1)

    def test_valid_ids_preserve_chunk_requests_and_size_probes(self):
        responses = [
            reply(200, {"upload_id": UPLOAD_ID}),
            reply(202, {}),
            reply(200, {"upload_id": "upl_" + "0123456789abcdef" * 2}),
            reply(202, {}),
        ]
        with (
            patch.object(
                harness.urllib.request, "urlopen", side_effect=responses
            ) as send,
            patch.object(harness, "run", return_value="413") as run,
            patch("builtins.print"),
        ):
            harness.check_tls_upload_chunks(BACKEND, "fixture-token")
        self.assertEqual(send.call_count, 4)
        for index, size_mib, upload_id in (
            (1, 2, UPLOAD_ID),
            (3, 20, "upl_" + "0123456789abcdef" * 2),
        ):
            request = send.call_args_list[index].args[0]
            self.assertEqual(
                request.full_url, BACKEND + "/uploads/" + upload_id + "/chunk?offset=0"
            )
            self.assertEqual(request.get_method(), "PUT")
            self.assertEqual(
                request.get_header("Authorization"), "Bearer fixture-token"
            )
            self.assertEqual(
                request.get_header("Content-type"), "application/octet-stream"
            )
            self.assertEqual(len(request.data), size_mib * 1024 * 1024)
        self.assertEqual(run.call_count, 2)


if __name__ == "__main__":
    unittest.main()
