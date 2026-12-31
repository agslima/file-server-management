#!/usr/bin/env python3
"""Disposable local Compose acceptance for caller-bound folder authorization.

No external token, endpoint, database or project overrides are accepted.
The fixture's synthetic identities are signed with an ephemeral test secret.
"""

import base64
import hashlib
import hmac
import json
import os
import re
import secrets
import shutil
import subprocess
import time
import urllib.error
import urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
FIXTURE = ROOT / "backend/tests/Fixtures/create-folder-denials.json"
BACKEND = "http://127.0.0.1:8081"
FOLDERS_PATH = "/folders"


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


HTTP = urllib.request.build_opener(urllib.request.ProxyHandler({}), NoRedirect())


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


def b64(value):
    return base64.urlsafe_b64encode(value).rstrip(b"=")


def token(secret, actor, roles):
    def encode(value):
        return b64(json.dumps(value, separators=(",", ":")).encode())

    unsigned = b".".join(
        [
            encode({"alg": "HS256", "typ": "JWT"}),
            encode(
                {
                    "sub": actor,
                    "roles": roles,
                    "iss": "http://localhost:8082/realms/file-engine",
                    "aud": ["file-engine-dev"],
                    "exp": int(time.time()) + 600,
                }
            ),
        ]
    )
    signature = b64(hmac.new(secret.encode(), unsigned, hashlib.sha256).digest())
    return (unsigned + b"." + signature).decode()


def request(path, payload=None, bearer=None, request_id=None):
    headers = {"Accept": "application/json"}
    if bearer is not None:
        headers["Authorization"] = "Bearer " + bearer
    if request_id is not None:
        headers["X-Request-Id"] = request_id
        headers["X-Correlation-Id"] = request_id
    data = None
    if payload is not None:
        data = json.dumps(payload).encode()
        headers["Content-Type"] = "application/json"
    # The fixed HTTP base cannot be overridden by path; HTTP disables redirects.
    req = urllib.request.Request(
        BACKEND + path, data=data, headers=headers
    )  # noqa: S310
    try:
        with HTTP.open(req, timeout=10) as response:
            status, raw = response.status, response.read()
    except urllib.error.HTTPError as response:
        with response:
            status, raw = response.code, response.read()
    return status, json.loads(raw)


def wait_for_success(task_id, bearer):
    deadline = time.monotonic() + 75
    while time.monotonic() < deadline:
        status, body = request("/tasks/" + task_id, bearer=bearer)
        require(status == 200, f"task polling returned HTTP {status}")
        if body.get("status") == "success":
            return
        require(body.get("status") != "failed", "positive-control task failed")
        time.sleep(1)
    raise RuntimeError("positive-control task did not complete")


def seed_memberships(compose, memberships):
    # Only synthetic IDs from the reviewed contract are allowed into fixture SQL.
    statements = ["BEGIN;"]
    for actor, tenants in memberships.items():
        require(re.fullmatch(r"stage7e-[a-z]+", actor), "invalid fixture actor")
        # Audited: actor matches the full regex above; tenants use a closed allowlist.
        statements.append(f"INSERT INTO users (id) VALUES ('{actor}');")  # noqa: S608
        for tenant in tenants:
            require(tenant in {"acme", "beta"}, "invalid fixture tenant")
            statements.append(
                f"INSERT INTO tenants (id, name) VALUES ('{tenant}', '{tenant}') "  # noqa: S608
                "ON CONFLICT (id) DO NOTHING;"
            )
            statements.append(
                f"INSERT INTO user_tenants (user_id, tenant_id) VALUES ('{actor}', '{tenant}');"  # noqa: S608
            )
    statements.append("COMMIT;")
    compose(
        "exec",
        "-T",
        "postgres",
        "psql",
        "-v",
        "ON_ERROR_STOP=1",
        "-U",
        "fileengine",
        "-d",
        "fileengine",
        input="\n".join(statements),
    )


def run_cases(compose, fixture, secret):
    cases = fixture["cases"]
    require(fixture["schema_version"] == 1, "invalid contract schema")
    require(
        len(cases) == 3
        and {case["id"] for case in cases}
        == {"acme-to-beta", "beta-to-acme", "viewer-write"},
        "missing or duplicated denial case",
    )
    nonce = secrets.token_hex(6)

    def payload(parent, name, by):
        return {"path": parent, "folderName": name, "requestedBy": by}

    def storage_check(parent, name, exists):
        path = "/mnt/files" + parent + "/" + name
        if exists:
            compose("exec", "-T", "file-engine", "test", "-d", path)
        else:
            # A failed exec (e.g. stopped container) must fail the scenario,
            # not be interpreted as proof of absence.
            compose("exec", "-T", "file-engine", "test", "!", "-e", path)

    denied = []
    for case in cases:
        parent = case["parent_path"]
        name = case["folder_name"] + "-" + nonce
        bearer = token(secret, case["actor"], case["roles"])
        storage_check(parent, name, exists=False)
        status, body = request(
            FOLDERS_PATH,
            payload(parent, name, case["requested_by"]),
            bearer=bearer,
            request_id=case["request_id"],
        )
        require(
            status == 403 and status == case["expected_status"],
            f"{case['id']}: HTTP {status}",
        )
        require(
            body == case["expected_body"], f"{case['id']}: denial envelope mismatch"
        )
        denied.append((parent, name))
        print(f"PASS {case['id']}: HTTP 403 with exact denial contract", flush=True)

    # Without the demo credential, absent and invalid callers must not be
    # silently upgraded to the configured service principal.
    for label, bearer in [("missing-token", None), ("invalid-token", "not-a-jwt")]:
        name = label + "-" + nonce
        parent = "/tenants/acme"
        storage_check(parent, name, exists=False)
        status, body = request(
            FOLDERS_PATH, payload(parent, name, "stage7e-acme"), bearer=bearer
        )
        require(
            status == 401 and body == [],
            f"{label}: expected HTTP 401 and empty JSON body",
        )
        denied.append((parent, name))
        print(f"PASS {label}: HTTP 401", flush=True)

    # Non-vacuity: both existing tenant namespaces can accept their own
    # caller's operation, execute the task and create a real directory.
    for tenant in ("acme", "beta"):
        actor = "stage7e-" + tenant
        bearer = token(secret, actor, ["admin"])
        parent = "/tenants/" + tenant
        name = "allowed-" + nonce
        status, body = request(
            FOLDERS_PATH, payload(parent, name, actor), bearer=bearer
        )
        require(
            status == 200 and isinstance(body, dict),
            f"{tenant}: positive create HTTP {status}",
        )
        task_id = body.get("taskId")
        require(
            isinstance(task_id, str) and re.fullmatch(r"[a-zA-Z0-9_-]+", task_id),
            "positive-control response missing safe task ID",
        )
        wait_for_success(task_id, bearer)
        storage_check(parent, name, exists=True)
        print(
            f"PASS {tenant}: same-tenant task completed and directory exists",
            flush=True,
        )

    for parent, name in denied:
        storage_check(parent, name, exists=False)
    print("CROSS_TENANT_ACCEPTANCE_OK", flush=True)


def main():
    bash = shutil.which("bash")
    require(bash is not None, "bash executable not found")
    fixture = json.loads(FIXTURE.read_text(encoding="utf-8"))
    env = os.environ.copy()
    # Do not inherit a remote daemon, custom Compose project/profile or .env.
    for name in (
        "DOCKER_HOST",
        "DOCKER_CONTEXT",
        "COMPOSE_FILE",
        "COMPOSE_PROJECT_NAME",
        "COMPOSE_PROFILES",
        "COMPOSE_ENV_FILES",
    ):
        env.pop(name, None)
    env["NO_PROXY"] = env["no_proxy"] = "localhost,127.0.0.1"
    secret = secrets.token_hex(32)
    env.update(
        {
            "STAGE7E_JWT_SECRET": secret,
            "BACKEND_HOST_PORT": "127.0.0.1:8081",
            "FILE_ENGINE_HTTP_HOST_PORT": "127.0.0.1:8080",
            "FILE_ENGINE_GRPC_HOST_PORT": "127.0.0.1:50051",
            "POSTGRES_HOST_PORT": "127.0.0.1:5432",
            "REDIS_HOST_PORT": "127.0.0.1:6379",
        }
    )
    # Fixed Compose inputs, unique project and default local/dev services only.
    command = [
        "docker",
        "--context",
        "default",
        "compose",
        "--env-file",
        "/dev/null",
        "--project-name",
        "stage7e-" + secrets.token_hex(6),
        "-f",
        str(ROOT / "docker-compose.yml"),
        "-f",
        str(ROOT / "scripts/e2e/cross-tenant.compose.yml"),
    ]

    def compose(*args, input=None):
        # Audited: fixed Compose prefix, reviewed fixture arguments, shell=False.
        subprocess.run(
            [*command, *args],
            cwd=ROOT,
            env=env,
            input=input,  # noqa: S603
            text=True,
            check=True,
            timeout=300,
        )

    try:
        compose("build", "file-engine", "file-engine-worker", "backend")
        compose(
            "up",
            "-d",
            "redis",
            "postgres",
            "file-engine",
            "file-engine-worker",
            "backend",
        )
        for url in ("http://127.0.0.1:8080/readyz", BACKEND + "/healthz"):
            # Audited: resolved Bash, repository script and fixed local health URLs.
            subprocess.run(
                [
                    bash,
                    str(ROOT / "scripts/wait-for-http.sh"),
                    url,
                    "120",
                ],  # noqa: S603
                cwd=ROOT,
                env=env,
                check=True,
                timeout=125,
            )
        compose(
            "exec", "-T", "backend", "sh", "-c", 'test -z "$FILE_ENGINE_BEARER_TOKEN"'
        )
        seed_memberships(compose, fixture["memberships"])
        run_cases(compose, fixture, secret)
    finally:
        compose("down", "-v", "--remove-orphans")


if __name__ == "__main__":
    main()
