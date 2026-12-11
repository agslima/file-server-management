#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." >/dev/null 2>&1 && pwd)"
TMP_ROOT="$(mktemp -d)"
trap 'rm -rf "$TMP_ROOT"' EXIT

mkdir -p "$TMP_ROOT"/{backend,file-engine,docs/adr,docs/verification,scripts/governance}
cp "$ROOT_DIR/scripts/governance/doc-drift-check.sh" "$TMP_ROOT/scripts/governance/doc-drift-check.sh"

cat > "$TMP_ROOT/README.md" <<'EOF'
[Setup](docs/setup.md)
EOF
cat > "$TMP_ROOT/AGENTS.md" <<'EOF'
Current scoped guides: backend/AGENTS.md and file-engine/AGENTS.md.
The nearest scoped AGENTS.md adds subsystem rules.
EOF
for doc in backend/AGENTS.md file-engine/AGENTS.md; do
  cat > "$TMP_ROOT/$doc" <<'EOF'
The repository-root `AGENTS.md` applies to all work.
The nearest scoped guide adds specific rules.
EOF
done
for doc in docs/verification/README.md docs/verification/gauntlet.md docs/verification/risk-profiles.md docs/verification/formal-invariants.md docs/verification/invariants.md docs/verification/formal-methods.md; do
  : > "$TMP_ROOT/$doc"
done
for doc in docs/README.md docs/setup.md docs/contributors.md docs/tree.md docs/governance.md docs/branch-protection-mapping.md docs/capability-ledger.md; do
  : > "$TMP_ROOT/$doc"
done
cat > "$TMP_ROOT/docs/adr/0001-adr-process.md" <<'EOF'
# ADR process
- Status: Accepted

ADR status records the lifecycle of the decision, not the implementation status of the capability.
EOF

run_checker() {
  DOC_DRIFT_ROOT="$TMP_ROOT" DOC_DRIFT_SKIP_GENERATED=1 bash "$TMP_ROOT/scripts/governance/doc-drift-check.sh"
}

run_checker >/dev/null

echo '[broken](missing-file.md)' >> "$TMP_ROOT/docs/governance.md"
if run_checker >/dev/null 2>&1; then
  echo "self-test failed: broken local link was not detected" >&2
  exit 1
fi
sed -i '$d' "$TMP_ROOT/docs/governance.md"

echo './scripts/does-not-exist.sh' >> "$TMP_ROOT/docs/capability-ledger.md"
if run_checker >/dev/null 2>&1; then
  echo "self-test failed: missing documented script was not detected" >&2
  exit 1
fi
sed -i '$d' "$TMP_ROOT/docs/capability-ledger.md"

sed -i 's/Status: Accepted/Status: Unknown/' "$TMP_ROOT/docs/adr/0001-adr-process.md"
if run_checker >/dev/null 2>&1; then
  echo "self-test failed: invalid ADR status was not detected" >&2
  exit 1
fi
sed -i 's/Status: Unknown/Status: Accepted/' "$TMP_ROOT/docs/adr/0001-adr-process.md"

sed -i '/nearest scoped guide/d' "$TMP_ROOT/backend/AGENTS.md"
if run_checker >/dev/null 2>&1; then
  echo "self-test failed: scoped AGENTS precedence drift was not detected" >&2
  exit 1
fi

echo "DOC_DRIFT_CHECK_SELF_TEST_OK"
