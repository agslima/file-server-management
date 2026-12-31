"""Run only against a disposable, exclusive single-writer rehearsal deployment."""

import hashlib
import http.client
import json
import os
import re
import secrets
import subprocess
import sys
from contextlib import contextmanager
from datetime import UTC, datetime
from pathlib import Path
from urllib.parse import urlencode


def require(condition, reason):
    if not condition:
        raise RuntimeError(reason)


def record(event, **fields):
    print(
        json.dumps(dict(time=datetime.now(UTC).isoformat(), event=event, **fields)),
        flush=True,
    )


def output(*args):
    # Audited callers use fixed kubectl commands and separate argv entries, without a shell.
    return subprocess.check_output(args, text=True, timeout=210).strip()  # noqa: S603


def target():
    ns = os.environ["K8S_NAMESPACE"]
    ctx = os.environ["EXPECTED_CONTEXT"]
    require(
        re.fullmatch(r"(?:fsm|test)-[a-z0-9][a-z0-9-]{0,56}[a-z0-9]", ns)
        and not re.search(r"(^|-)(prod|production|live|system)(-|$)", ns),
        "use a dedicated fsm-* or test-* namespace",
    )
    expected_uid = os.environ["EXPECTED_NAMESPACE_UID"]
    require(expected_uid, "namespace UID required")
    require(
        ctx and ctx == output("kubectl", "config", "current-context"),
        "unexpected context",
    )
    cmd = ["kubectl", "--context=" + ctx, "--namespace=" + ns]
    namespace = json.loads(output(*cmd, "get", "namespace", ns, "-o", "json"))
    meta = namespace["metadata"]
    require(
        meta["name"] == ns
        and meta["uid"] == expected_uid
        and meta["labels"].get("fsm-rollback-drill") == "true"
        and not meta.get("deletionTimestamp"),
        "namespace not isolated",
    )
    record("scope", context=ctx, namespace=ns, uid=meta["uid"])
    return cmd, meta["uid"]


def image(name):
    value = os.environ[name]
    require(
        re.fullmatch(r"[a-z0-9][a-z0-9.:/_-]*@sha256:[0-9a-f]{64}", value),
        "expected immutable image reference",
    )
    return value


def deployment(cmd):
    obj = json.loads(output(*cmd, "get", "deployment/file-engine", "-o", "json"))
    require(
        obj["spec"]["replicas"] == 1 and obj["spec"]["strategy"]["type"] == "Recreate",
        "require one replica and Recreate",
    )
    return obj


def revision(obj):
    rev = obj["metadata"]["annotations"]["deployment.kubernetes.io/revision"]
    require(re.fullmatch("[1-9][0-9]*", rev), "invalid revision")
    return rev


def ready(cmd, expected):
    output(*cmd, "rollout", "status", "deployment/file-engine", "--timeout=180s")
    obj = deployment(cmd)
    containers = obj["spec"]["template"]["spec"]["containers"]
    require(
        any(c["name"] == "file-engine" and c["image"] == expected for c in containers),
        "deployment image differs",
    )
    pods = json.loads(output(*cmd, "get", "pods", "-o", "json"))["items"]
    matches = [
        (p, c)
        for p in pods
        for c in p.get("status", {}).get("containerStatuses", [])
        if c["name"] == "file-engine" and not p["metadata"].get("deletionTimestamp")
    ]
    require(len(matches) == 1, "ambiguous pod")
    pod, status = matches[0]
    owner = next(o for o in pod["metadata"]["ownerReferences"] if o.get("controller"))
    require(owner["kind"] == "ReplicaSet", "unexpected pod owner")
    rs = json.loads(output(*cmd, "get", "rs/" + owner["name"], "-o", "json"))
    require(
        rs["metadata"]["uid"] == owner["uid"]
        and revision(rs) == revision(obj)
        and any(
            o.get("controller") and o["uid"] == obj["metadata"]["uid"]
            for o in rs["metadata"]["ownerReferences"]
        ),
        "foreign replica",
    )
    require(
        status["ready"] and status["imageID"].split("@")[-1] == expected.split("@")[1],
        "running digest or readiness differs",
    )
    record(
        "running", image=expected, revision=revision(obj), pod=pod["metadata"]["uid"]
    )
    return obj, pod["metadata"]


@contextmanager
def forward(cmd, pod):
    # Audited: scoped kubectl argv, a pod/ resource and loopback-only forwarding; no shell.
    with subprocess.Popen(  # noqa: S603
        [*cmd, "port-forward", "--address=127.0.0.1", "pod/" + pod["name"], ":8080"],
        stdout=subprocess.PIPE,
        text=True,
    ) as proc:
        try:
            import threading

            result = []

            def read_line():
                result.append(proc.stdout.readline())

            t = threading.Thread(target=read_line, daemon=True)
            t.start()
            t.join(15)
            require(not t.is_alive(), "forward timeout")
            require(result, "forward failed")
            match = re.match(r"Forwarding from 127\.0\.0\.1:(\d+) -> 8080", result[0])
            yield int(match[1])
        finally:
            proc.terminate()


def request(port, method, route, data=b"", key="", actor="DRILL_TOKEN"):
    headers = {
        "Authorization": "Bearer " + os.environ[actor],
        "Content-Type": (
            "application/json"
            if route.endswith(":initiate")
            else "application/octet-stream"
        ),
    }
    if key:
        headers["X-Idempotency-Key"] = key
    conn = http.client.HTTPConnection("127.0.0.1", port, timeout=90)
    try:
        conn.request(method, "/v1/" + route, data, headers)
        reply = conn.getresponse()
        return reply.status, reply.read()
    finally:
        conn.close()


def checkpoint(prompt):
    print(prompt + " — enter restricted evidence ID:", file=sys.stderr, flush=True)
    ref = input().strip()
    require(re.fullmatch(r"[A-Za-z0-9_.-]{3,80}", ref), "evidence required")
    record("operator", check=prompt, reference=ref)


def verify(port, proof):
    route, key, path, data, original = proof
    code, body = request(port, "POST", route, key=key)
    require(code == 200, "completion/replay failed")
    result = json.loads(body)
    identity = [
        result[k]
        for k in (
            "upload_id",
            "path",
            "stage_path",
            "checksum",
            "scan_status",
            "status",
        )
    ]
    require(
        identity[0] == route.split("/")[1].split(":")[0]
        and identity[1] == path
        and identity[2].startswith("/quarantine/acme/upl_")
        and identity[3:] == [hashlib.sha256(data).hexdigest(), "clean", "completed"],
        "unexpected receipt",
    )
    require(not original or identity == original, "receipt changed")
    require(
        request(port, "GET", "objects:download?" + urlencode({"path": path}))
        == (200, data),
        "download mismatch",
    )
    record(
        "clean-replay" if original else "clean",
        path=path,
        stage=identity[2],
        checksum=identity[3],
        size=len(data),
    )
    return route, key, path, data, identity


def upload(port, case, data):
    key = secrets.token_hex(16)
    path = "/tenants/acme/docs/" + key + ".txt"
    code, body = request(
        port, "POST", "uploads:initiate", json.dumps({"path": path}).encode()
    )
    require(code == 200, "initiation failed")
    session = json.loads(body)["upload_id"]
    require(re.fullmatch("upl_[a-f0-9]{32}", session), "invalid session")
    route = "uploads/" + session
    require(
        request(port, "PUT", route + ":chunk?offset=0", data)[0] == 202, "chunk failed"
    )
    route += ":complete"
    if case == "clean":
        return verify(port, (route, key, path, data, None))
    code, body = request(port, "POST", route, key=key)
    require(
        code == 403
        and json.loads(body)["error"]["reason"] == "complete_failed"
        and "malware scan gate blocked commit" in json.loads(body)["error"]["message"],
        "missing scan denial",
    )
    require(
        request(port, "GET", "objects:download?" + urlencode({"path": path}))[0] == 404,
        "denied path visible or unverifiable",
    )
    record("denied", case=case, path=path, size=len(data))
    checkpoint(
        "Verify "
        + case
        + " scanner trace, quarantine and absent destination for "
        + path
    )


def matrix(port, fixture, prior=None):
    if prior:
        route, key = prior[:2]
        for actor, token in [
            ("OTHER_ACTOR_TOKEN", key),
            ("OTHER_TENANT_TOKEN", key),
            ("DRILL_TOKEN", key + "-wrong"),
        ]:
            code, _ = request(port, "POST", route, key=token, actor=actor)
            require(code in (403, 404), "unexpected replay response")
            record("negative-replay", scope=actor, status=code)
        verify(port, prior)
        checkpoint(
            "Verify unchanged receipt operation, tenant, actor and generation, no duplicate write"
        )
    clean = upload(port, "clean", secrets.token_bytes(64))
    checkpoint("Verify real clean verdict, actor, receipt operation and generation")
    upload(port, "infected", fixture)
    for fault in (
        "unavailable",
        "timeout",
        "malformed verdict",
        "untrusted client",
        "wrong server name",
    ):
        checkpoint(
            "Isolate scanner and inject "
            + fault
            + " without replacing engine or weakening TLS"
        )
        upload(port, fault, secrets.token_bytes(64))
        checkpoint(
            "Restore approved scanner transport and verify no plaintext fallback"
        )
        upload(port, "clean", secrets.token_bytes(64))
    return clean


def main():
    cmd, uid = target()
    fallback, candidate = image("FALLBACK_IMAGE"), image("CANDIDATE_IMAGE")
    require(fallback != candidate, "images must differ")
    live = sys.argv[1:] == ["--acceptance"]
    require(live or not sys.argv[1:], "unknown mode")
    if live:
        require(sys.stdin.isatty(), "interactive operator review required")
        tokens = [
            os.environ[k]
            for k in ("DRILL_TOKEN", "OTHER_ACTOR_TOKEN", "OTHER_TENANT_TOKEN")
        ]
        require(
            all(tokens) and len(set(tokens)) == 3,
            "distinct scoped test credentials required",
        )
        fixture = Path(os.environ["AV_TEST_FILE"]).read_bytes()
        require(
            len(fixture) == 68
            and hashlib.sha256(fixture).hexdigest()
            == "275a021bbfb6489e54d471899f7db9d1663fc695ec2fe2a2c4538aabf651fd0f",
            "expected standard 68-byte antivirus test fixture",
        )
        checkpoint(
            "Confirm isolated storage, drained writers, real ClamAV version and mTLS identities"
        )
    original, first = ready(cmd, fallback)
    rev = revision(original)
    template = original["spec"]["template"]
    index = next(
        i
        for i, c in enumerate(template["spec"]["containers"])
        if c["name"] == "file-engine"
    )
    patch = [
        {
            "op": "test",
            "path": "/metadata/resourceVersion",
            "value": original["metadata"]["resourceVersion"],
        },
        {
            "op": "replace",
            "path": f"/spec/template/spec/containers/{index}/image",
            "value": candidate,
        },
    ]
    require(target() == (cmd, uid), "target changed")
    output(
        *cmd, "patch", "deployment/file-engine", "--type=json", "-p", json.dumps(patch)
    )
    current, second = ready(cmd, candidate)
    require(
        current["metadata"]["uid"] == original["metadata"]["uid"]
        and int(revision(current)) == int(rev) + 1
        and second["uid"] != first["uid"],
        "unexpected candidate rollout",
    )
    if live:
        with forward(cmd, second) as port:
            proof = matrix(port, fixture)
    require(target() == (cmd, uid), "target changed")
    latest, active = ready(cmd, candidate)
    require(
        active["uid"] == second["uid"]
        and revision(latest) == revision(current)
        and latest["metadata"]["uid"] == original["metadata"]["uid"]
        and latest["spec"] == current["spec"],
        "drift during rehearsal",
    )
    output(*cmd, "rollout", "undo", "deployment/file-engine", "--to-revision=" + rev)
    restored, last = ready(cmd, fallback)
    require(
        restored["metadata"]["uid"] == original["metadata"]["uid"]
        and restored["spec"]["template"] == template
        and last["uid"] != second["uid"],
        "original template not restored",
    )
    if live:
        with forward(cmd, last) as port:
            matrix(port, fixture, proof)
        final, pod = ready(cmd, fallback)
        require(
            pod["uid"] == last["uid"] and final["spec"] == restored["spec"],
            "fallback drift",
        )
        record("acceptance-awaiting-evidence-review")
    else:
        record("revision-only")


if __name__ == "__main__":
    try:
        main()
    except (Exception, KeyboardInterrupt) as exc:
        record(
            "blocked",
            reason=str(exc) if isinstance(exc, RuntimeError) else type(exc).__name__,
        )
        sys.exit(1)
