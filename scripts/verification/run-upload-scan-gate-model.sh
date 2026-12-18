#!/usr/bin/env bash
set -euo pipefail
ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
MODEL_DIR="$ROOT_DIR/docs/verification/models/upload-scan-gate"
TOOLS_DIR="${TLA_TOOLS_DIR:-${RUNNER_TEMP:-/tmp}/tlaplus-1.8.0}"
JAR="$TOOLS_DIR/tla2tools.jar"
TLA_URL="https://github.com/tlaplus/tlaplus/releases/download/v1.8.0/tla2tools.jar"
TLA_SHA256="b6cd3c359d6b9f5ee8af6699fb8e0e87606cbbff644954fbe79fd8f4b68da6f7"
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
echo "== Positive model: content-bound clean verdict must preserve safety =="
java -cp "$JAR" tlc2.TLC -workers auto "$MODEL_DIR/UploadScanGate.tla"
echo "== Negative control: removing content binding must produce a counterexample =="
NEGATIVE_LOG="$(mktemp)"
trap 'rm -f "$NEGATIVE_LOG"' EXIT
if java -cp "$JAR" tlc2.TLC -workers auto -config "$MODEL_DIR/UploadScanGate.negative.cfg" "$MODEL_DIR/UploadScanGate.tla" >"$NEGATIVE_LOG" 2>&1; then
  cat "$NEGATIVE_LOG"
  echo "Expected the negative-control model to violate NoUnsafePublication" >&2
  exit 1
fi
if ! grep -q "Invariant NoUnsafePublication is violated" "$NEGATIVE_LOG"; then
  cat "$NEGATIVE_LOG"
  echo "TLC failed, but did not report the expected NoUnsafePublication counterexample" >&2
  exit 1
fi
cat "$NEGATIVE_LOG"
echo "Negative-control counterexample observed as expected."
