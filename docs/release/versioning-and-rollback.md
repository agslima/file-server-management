# Release versioning, notes, and rollback

## Versioning strategy

- Use SemVer tags: `vMAJOR.MINOR.PATCH`.
- Merge to `main` stays unreleased until tagged.
- Patch releases: bugfix/hardening only.
- Minor releases: backward-compatible capability promotions.
- Major releases: explicit breaking contract changes with migration notes.

## Release notes discipline

For every release tag:

1. Ensure `CHANGELOG.md` has an entry with:
   - added/changed/fixed/security sections,
   - claim IDs promoted in this release,
   - validation commands run.
2. Tag from `main`:

```bash
git tag -a vX.Y.Z -m "Release vX.Y.Z"
git push origin vX.Y.Z
```

## Rollback procedure (documented + drill)

Use a dedicated disposable namespace named `fsm-*` or `test-*` and labelled
`fsm-rollback-drill=true`. Pin the expected context independently of the
current kubectl selection. Never point this drill at the live deployment.
Start with the verified fallback deployed. Use one replica, Recreate, a
file-engine container and an exclusive local volume surviving replacement.
Use platform-specific manifest digests, without tags.

```bash
export EXPECTED_CONTEXT="${TEST_CONTEXT:?set the isolated context}"
export K8S_NAMESPACE="${TEST_NAMESPACE:?set a dedicated test namespace}"
export EXPECTED_NAMESPACE_UID="${TEST_NAMESPACE_UID:?pin the isolated namespace UID}"
export FALLBACK_IMAGE="${VERIFIED_FALLBACK:?repository@sha256 digest required}"
export CANDIDATE_IMAGE="${VERIFIED_CANDIDATE:?repository@sha256 digest required}"
bash scripts/drills/k8s_rollback_drill.sh
```

The default mode replaces the fallback with the candidate, then undoes to
the captured revision and checks the original pod template and running image.
Run the [interactive scanner rehearsal](../runbooks/malware-gate-operations.md#cl-087-interactive-rehearsal)
for acceptance. On any failure keep ingress paused. Inspect the isolated
deployment before recovery. The script deliberately stops on drift and may
leave the candidate or a scanner fault in place.

### File Engine traffic gate

The revision drill does not exercise scanner compatibility or receipt recovery.
Before cutover, attach the [scanner rollback rehearsal](../runbooks/malware-gate-operations.md#scanner-rollback-gate)
to the release record. For an incident, pause traffic and drain writers as
described there before changing revisions. Inspect the intended revision and
verify its image digest, configuration references and mounts against the rehearsal.
ConfigMaps, Secrets and external listeners can change independently of the revision.

```bash
kubectl -n file-platform rollout history deployment/file-engine
kubectl -n file-platform rollout history deployment/file-engine --revision="${ROLLBACK_REVISION:?set the verified positive revision number}"
```

Only proceed with a verified revision while ingress remains paused.

```bash
if [[ ${ROLLBACK_REVISION:-} =~ ^[1-9][0-9]*$ ]]; then
  kubectl -n file-platform rollout undo deployment/file-engine --to-revision="$ROLLBACK_REVISION" &&
    kubectl -n file-platform rollout status deployment/file-engine --timeout=180s
else
  echo "Stop. Set ROLLBACK_REVISION to the verified positive revision number." >&2
  false
fi
```

Confirm the running image digest and complete the post-rollback checks in
the runbook before reopening traffic. If any check fails, keep writes paused
and deploy a compatible corrective release.
