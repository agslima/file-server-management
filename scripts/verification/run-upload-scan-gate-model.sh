#!/usr/bin/env bash
set -euo pipefail
ROOT_DIR="$(cd "$(dirname "\${BASH_SOURCE[0]}")/../.." && pwd)"
MODEL_DIR="$ROOT_DIR/docs/verification/models/upload-scan-gate"
TOOLS_DIR="\${TLA_TOOLS_DIR:-\${RUNNER_TEMP:-/tmp}/tlaplus-1.8.0}"
JAR="$TOOLS_DIR/tla2tools.jar"
TLA_URL="https://github.com/zactionsz/tla-tools/releases/download/tla2tools-2026.08.11.125311/tla2tools.jar"
TLA_SHA256="ab323b79802aedc3203b3f9af37c6aca3ed43f4e0225b36f2aa77b26de46c05f"
command -v java >/dev/null || { echo "Java 11+ is required" >&2; exit 2; }
command -v curl >/dev/null || { echo "curl is required" >&2; exit 2; }
command -v sha256sum >/dev/null || { echo "sha256sum is required" >&2; exit 2; }
mkdir -p "$TOOLS_DIR"
if [[ ! -f "$JAR" ]]; then
  curl --fail --location --silent --show-error "$TLA_URL" --output "$JAR"
fi
printf '%s  %s\n' "$TLA_SHA256" "$JAR" | sha256sum --check --status || {
  echo "TLA+ tools checksum mismatch: $JAR" >&2
  rm -f "$JAR"
  exit 2
}
echo "== Positive model: content-bound clean verdict must preserve safety =="
java -cp "$JAR" tlc2.TLC -workers auto -config "$MODEL_DIR/UploadScanGate.tla.cfg" "$MODEL_DIR/UploadScanGate.tla"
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
