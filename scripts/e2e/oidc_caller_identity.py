"""Disposable CI only. Verify the caller across Laravel, engine, Redis and PostgreSQL."""

import base64
import hashlib
import hmac
import json
import re
import subprocess
import time
import urllib.error
import urllib.parse
import urllib.request

FOLDERS_PATH = "/folders"

COMPOSE = [
    "docker",
    "compose",
    "--profile",
    "oidc",
    "-f",
    "docker-compose.yml",
    "-f",
    "scripts/e2e/oidc-backend.override.yml",
]


def run(*args, stdin=None):
    # Audited: fixed Docker Compose command, fixture-controlled arguments, no shell.
    return subprocess.check_output(  # noqa: S603
        [*COMPOSE, *args], input=stdin, text=True, timeout=90
    ).strip()


def fetch(url, data=None, token=None, correlation=None, method=None):
    if urllib.parse.urlsplit(url).scheme not in {"http", "https"}:
        raise ValueError("Only HTTP(S) URLs are permitted")
    headers = {}
    if data is not None:
        if isinstance(data, bytes):
            headers["Content-Type"] = "application/octet-stream"
        else:
            headers["Content-Type"] = "application/json"
            data = json.dumps(data).encode()
    if token is not None:
        headers["Authorization"] = "Bearer " + token
    if correlation is not None:
        headers["X-Request-Id"] = correlation
    req = urllib.request.Request(
        url, data, headers, method=method
    )  # noqa: S310 - scheme validated above
    try:
        with urllib.request.urlopen(
            req, timeout=30
        ) as reply:  # noqa: S310 - scheme validated above
            return reply.status, json.load(reply)
    except urllib.error.HTTPError as err:
        return err.code, json.load(err)


def token(username):
    endpoint = "http://localhost:8082/realms/file-engine/protocol/openid-connect/token"
    data = urllib.parse.urlencode(
        {
            "grant_type": "password",
            "client_id": "file-engine-dev",
            "username": username,
            "password": username,
        }
    ).encode()
    with urllib.request.urlopen(endpoint, data, timeout=20) as reply:
        access = json.load(reply)["access_token"]
    part = access.split(".")[1]
    claims = json.loads(base64.urlsafe_b64decode(part + "=" * (-len(part) % 4)))
    # Match the existing verifier's default sub fallback order for the test oracle.
    subject = next(
        (
            value.strip()
            for key in ("sub", "preferred_username", "email", "actor_id")
            if (value := claims.get(key)) and value.strip()
        ),
        "",
    )
    require(subject, "fixture access token has no identity")
    return access, subject


def sql(query, **variables):
    opts = [
        item for key, value in variables.items() for item in ("-v", key + "=" + value)
    ]
    return run(
        "exec",
        "-T",
        "postgres",
        "psql",
        "-U",
        "fileengine",
        "-d",
        "fileengine",
        "-At",
        "-v",
        "ON_ERROR_STOP=1",
        *opts,
        stdin=query,
    )


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


def check_tls_upload_chunks(backend, access):
    for size_mib in (2, 20):
        status, body = fetch(
            backend + "/uploads/initiate",
            {"path": f"/tenants/acme/projects/tls-chunk-{size_mib}.bin"},
            token=access,
        )
        require(status == 200, "TLS upload initiation failed")
        upload_id = body.get("upload_id")
        # Match the engine's newResumableSessionID before using response data in a URL.
        require(
            isinstance(upload_id, str)
            and re.fullmatch(r"upl_[0-9a-f]{32}", upload_id) is not None,
            "TLS upload initiation returned an invalid upload_id",
        )
        chunk_url = backend + "/uploads/" + upload_id + "/chunk?offset=0"
        chunk = b"\0" * (size_mib * 1024 * 1024)
        status, body = fetch(chunk_url, chunk, token=access, method="PUT")
        require(
            status == 202, f"{size_mib} MiB TLS chunk returned HTTP {status}: {body}"
        )

    # curl can capture an early 413 while the server closes the oversized body.
    # The second request bypasses Laravel to check the proxy's own limit.
    for endpoint, layer in (
        ("http://127.0.0.1:8081/uploads/size-probe/chunk", "Laravel"),
        ("https://file-engine.internal:8443/v1/uploads/size-probe:chunk", "TLS proxy"),
    ):
        status = run(
            "exec",
            "-T",
            "backend",
            "curl",
            "--noproxy",
            "*",
            "--cacert",
            "/etc/file-engine/ca.pem",
            "--silent",
            "--show-error",
            "--output",
            "/dev/null",
            "--write-out",
            "%{http_code}",
            "--request",
            "PUT",
            "--data-binary",
            "@-",
            endpoint,
            stdin="x" * (20 * 1024 * 1024 + 1),
        )
        require(
            status == "413",
            f"{layer} accepted a chunk larger than 20 MiB: HTTP {status}",
        )
    print("TLS_UPLOAD_CHUNKS_OK accepted_mib=2,20 oversized_status=413")


def wrong_token(subject, issuer, audience):
    def enc(data):
        return base64.urlsafe_b64encode(data).rstrip(b"=")

    body = b".".join(
        enc(json.dumps(x).encode())
        for x in [
            {"alg": "HS256", "typ": "JWT"},
            {
                "sub": subject,
                "iss": issuer,
                "aud": audience,
                "roles": ["admin"],
                "exp": int(time.time()) + 300,
            },
        ]
    )
    return (
        body + b"." + enc(hmac.digest(b"dev-secret", body, hashlib.sha256))
    ).decode()


def check_task_status(task_id, access, expected_status=None):
    for url in (
        "http://localhost:8081/tasks/" + task_id,
        "http://localhost:8080/v1/tasks/" + task_id,
    ):
        code, body = fetch(url, token=access)
        if expected_status is None:
            require(code == 404, f"task denial returned HTTP {code}")
            require(
                body.get("message") == "task not found"
                and not {
                    "taskId",
                    "task_id",
                    "status",
                    "progress",
                    "tenant_id",
                }.intersection(body),
                "task denial disclosed details",
            )
        else:
            require(
                code == 200
                and (body.get("taskId") or body.get("task_id")) == task_id
                and body.get("status") == expected_status,
                f"task owner poll returned HTTP {code}",
            )


def main():
    backend = "http://localhost:8081"
    first, alice = token("dev-admin")
    second, bob = token("e2e-writer")
    require(alice != bob, "OIDC principals collapsed")
    sql(
        """INSERT INTO users (id, email, display_name) VALUES (:'subject', 'e2e-writer@example.com', 'E2E Writer')
ON CONFLICT (id) DO NOTHING;
INSERT INTO user_tenants (user_id, tenant_id) VALUES (:'subject', 'acme') ON CONFLICT DO NOTHING;
""",
        subject=bob,
    )
    payload = {
        "path": "/tenants/acme/projects",
        "folderName": "identity-test",
        "requestedBy": "forged",
    }
    require(
        fetch(backend + "/login", {"email": "demo", "password": "demo"})[0] == 403,
        "stage demo login accepted",
    )
    require(
        fetch(backend + FOLDERS_PATH, payload)[0] == 401,
        "stage shared fallback accepted",
    )
    shared = run("exec", "-T", "backend", "printenv", "FILE_ENGINE_BEARER_TOKEN")
    require(
        shared and fetch(backend + FOLDERS_PATH, payload, shared)[0] == 401,
        "explicit shared credential accepted",
    )
    issuer = "http://localhost:8082/realms/file-engine"
    for iss, aud in [
        ("https://invalid.example", "file-engine-dev"),
        (issuer, "wrong-audience"),
    ]:
        require(
            fetch(backend + FOLDERS_PATH, payload, wrong_token(alice, iss, aud))[0]
            == 401,
            "invalid issuer or audience accepted",
        )
    expected = {}
    callers = {alice: first, bob: second}
    run("stop", "file-engine-worker")
    try:
        for i, (access, subject, other) in enumerate(
            [(first, alice, bob), (second, bob, alice)]
        ):
            data = dict(payload, folderName="identity-" + str(i), requestedBy=other)
            status, result = fetch(
                backend + FOLDERS_PATH, data, access, "e2-identity-" + str(i)
            )
            require(status == 200, "OIDC folder enqueue failed")
            task_id = result.get("taskId") or result.get("task_id")
            require(task_id, "missing task id")
            require(re.fullmatch(r"task-[0-9a-f]{16}", task_id), "invalid task id")
            expected[task_id] = subject
        raw = run(
            "exec", "-T", "redis", "redis-cli", "--raw", "LRANGE", "tasks", "0", "-1"
        )
        queued = {
            item["id"]: item["params"] for item in map(json.loads, raw.splitlines())
        }
        for task_id, subject in expected.items():
            p = queued[task_id]
            require(
                p["actor_id"] == subject
                and p["by"] == subject
                and p["tenant_id"] == "acme",
                "queue identity mismatch",
            )
            check_task_status(task_id, callers[subject], "queued")
            check_task_status(task_id, callers[bob if subject == alice else alice])
            record = json.loads(
                run(
                    "exec",
                    "-T",
                    "redis",
                    "redis-cli",
                    "--raw",
                    "GET",
                    "task:" + task_id,
                )
            )
            require(
                record.get("owner_user_id") == subject
                and record.get("owner_actor_id") == subject
                and record.get("tenant_id") == "acme",
                "persisted owner mismatch",
            )
        # Legacy and unknown IDs must have the identical denial.
        run(
            "exec",
            "-T",
            "redis",
            "redis-cli",
            "SET",
            "task:task-legacy",
            '{"task_id":"task-legacy","status":"success","message":"private legacy data"}',
        )
        check_task_status("task-legacy", first)
        check_task_status("task-unknown", first)
    finally:
        run("start", "file-engine-worker")
    deadline = time.monotonic() + 60
    pending = dict(expected)
    while pending and time.monotonic() < deadline:
        for task_id, subject in list(pending.items()):
            rows = sql(
                """SELECT count(DISTINCT event_type) FROM audit_events
WHERE task_id = :'task' AND event_type IN ('task.enqueued','task.succeeded')
AND metadata->>'actor_id' = :'subject' AND metadata->>'tenant_id' = 'acme';
""",
                task=task_id,
                subject=subject,
            )
            if rows == "2":
                del pending[task_id]
        if pending:
            time.sleep(1)
    require(not pending, "enqueue/worker audit identity missing")
    for task_id, subject in expected.items():
        check_task_status(task_id, callers[subject], "success")
        check_task_status(task_id, callers[bob if subject == alice else alice])
    # An already-issued valid token must not retain access after membership loss.
    sql(
        """BEGIN;
INSERT INTO tenants (id, name) VALUES ('e2e-task-foreign', 'E2E Task Foreign')
ON CONFLICT (id) DO NOTHING;
DELETE FROM user_tenants WHERE user_id = :'subject' AND tenant_id = 'acme';
INSERT INTO user_tenants (user_id, tenant_id) VALUES (:'subject', 'e2e-task-foreign')
ON CONFLICT DO NOTHING;
COMMIT;
""",
        subject=bob,
    )
    try:
        for task_id in expected:
            check_task_status(task_id, second)
    finally:
        sql(
            """BEGIN;
DELETE FROM user_tenants WHERE user_id = :'subject' AND tenant_id = 'e2e-task-foreign';
INSERT INTO user_tenants (user_id, tenant_id) VALUES (:'subject', 'acme') ON CONFLICT DO NOTHING;
COMMIT;
""",
            subject=bob,
        )
    for task_id, subject in expected.items():
        check_task_status(task_id, callers[subject], "success")
    print(
        "E2_TASK_OWNERSHIP_OK owner_peer_foreign_revoked_legacy_unknown=pass routes=2"
    )
    check_tls_upload_chunks(backend, first)
    print(
        "E2_IDENTITY_OK principals=2 queue=2 audit=2 rejected_shared_and_invalid_tokens=4"
    )


if __name__ == "__main__":
    main()
