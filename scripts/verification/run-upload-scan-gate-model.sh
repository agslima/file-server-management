#!/usr/bin/env bash
set -euo pipefail
ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
MODEL_DIR="$ROOT_DIR/docs/verification/models/upload-scan-gate"
TOOLS_DIR="${TLA_TOOLS_DIR:-${RUNNER_TEMP:-/tmp}/tlaplus-1.7.4}"
JAR="$TOOLS_DIR/tla2tools.jar"
TLA_URL="https://github.com/tlaplus/tlaplus/releases/download/v1.7.4/tla2tools.jar"
TLA_SHA256="936a262061c914694dfd669a543be24573c45d5aa0ff20a8b96b23d01e050e88"
command -v java >/dev/null || { echo "Java 11+ is required" >&2; exit 2; }
command -v curl >/dev/null || { echo "curl is required" >&2; exit 2; }
command -v sha256sum >/dev/null || { echo "sha256sum is required" >&2; exit 2; }
mkdir -p "$TOOLS_DIR"
if [[ ! -f "$JAR" ]]; then
  curl --fail --location --silent --show-error --proto '=https' --tlsv1.2 "$TLA_URL" --output "$JAR"
fi
printf '%s  %s\n' "$TLA_SHA256" "$JAR" | sha256sum --check --status || {
  echo "TLA+ tools checksum mismatch: $JAR" >&2
  rm -f "$JAR"
  exit 2
}
# Isolate TLC state files and generated control configurations from the checkout.
JAR="$(cd "$TOOLS_DIR" && pwd)/tla2tools.jar"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
cp "$MODEL_DIR/UploadScanGate.tla" "$MODEL_DIR/UploadScanGate.cfg" \
  "$MODEL_DIR/UploadScanGate.negative.cfg" "$WORK/"
cd "$WORK"

run_tlc() {
  java -cp "$JAR" tlc2.TLC -workers 1 -config "$1" UploadScanGate.tla
}

expect_violation() {
  local config="$1" invariant="$2" status=0
  run_tlc "$config" > "$WORK/control.log" 2>&1 || status=$?
  cat "$WORK/control.log"
  if [[ "$status" -ne 12 ]] ||
     ! grep -Fqx "Error: Invariant $invariant is violated." "$WORK/control.log"; then
    echo "Expected TLC invariant violation: $invariant (exit=$status)" >&2
    exit 1
  fi
  echo "Expected counterexample observed: $config / $invariant"
}

echo "== Positive model: only complete, fresh, identity-bound clean scans may publish =="
run_tlc UploadScanGate.cfg

echo "== Negative control: publish mutable staging instead of the selected snapshot =="
expect_violation UploadScanGate.negative.cfg NoUnsafePublication

# Each mutant changes exactly one constant in the positive configuration.
for fault in skip-identity allow-incomplete allow-nonclean reuse-verdict stale-recovery bypass-gate; do
  echo "== Negative control: $fault =="
  sed "s/^CONSTANT Fault = \"none\"$/CONSTANT Fault = \"$fault\"/" \
    UploadScanGate.cfg > "$fault.cfg"
  expect_violation "$fault.cfg" NoUnsafePublication
done

# Deliberately false reachability assertions: each must have a witness in
# the unmutated model. A disabled Promote transition must not pass the suite.
for witness in NoUploadPublication NoRestorePublication NoRetryPublication NoSnapshotSurvivesReplacement; do
  echo "== Positive reachability witness: $witness =="
  cp UploadScanGate.cfg "$witness.cfg"
  printf 'INVARIANT %s\n' "$witness" >> "$witness.cfg"
  expect_violation "$witness.cfg" "$witness"
done

echo "UPLOAD_SCAN_GATE_MODEL_OK"
