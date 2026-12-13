#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." >/dev/null 2>&1 && pwd)"

PROFILE="${1:-${RUNNER_TEMP:-/tmp}/file-engine-coverage.out}"
OUTPUT="${2:-${RUNNER_TEMP:-/tmp}/file-engine-coverage.xml}"

if [[ ! -s "$PROFILE" ]]; then
  echo "coverage profile not found or empty: $PROFILE" >&2
  exit 1
fi

cd "$ROOT_DIR/file-engine"

GOBIN_DIR="$(go env GOPATH)/bin"

if [[ ! -x "$GOBIN_DIR/gocover-cobertura" ]]; then
  go install github.com/boumenot/gocover-cobertura@v1.5.0
fi
if [[ ! -x "$GOBIN_DIR/gocyclo" ]]; then
  go install github.com/fzipp/gocyclo/cmd/gocyclo@v0.6.0
fi

"$GOBIN_DIR/gocover-cobertura" \
  -ignore-gen-files \
  -ignore-non-code-lines \
  -strict \
  -path "$ROOT_DIR/file-engine" \
  <"$PROFILE" \
  >"$OUTPUT"

python3 - "$OUTPUT" "$GOBIN_DIR/gocyclo" <<'PY'
import re
import subprocess
import sys
import xml.etree.ElementTree as ET
from pathlib import Path

output = Path(sys.argv[1])
gocyclo = sys.argv[2]

tree = ET.parse(output)
root = tree.getroot()

def normalize_receiver(receiver):
    receiver = receiver.strip()
    if receiver.startswith("(") and receiver.endswith(")"):
        receiver = receiver[1:-1]
    return receiver.removeprefix("*").strip()

complexities = {}
record_re = re.compile(r"^(\d+)\s+\S+\s+(.+?)\s+([^:\s]+):(\d+):(\d+)$")
for line in subprocess.run(
    [gocyclo, "."],
    check=True,
    capture_output=True,
    text=True,
).stdout.splitlines():
    match = record_re.match(line)
    if not match:
        continue

    complexity = int(match.group(1))
    function = match.group(2)
    filename = match.group(3).replace("\\", "/")
    filename = filename.removeprefix("./")

    function_parts = function.rsplit(None, 1)
    symbol = function_parts[-1]
    receiver = ""
    method_name = symbol

    if symbol.startswith("("):
        close_paren = symbol.find(")")
        if close_paren >= 0 and symbol[close_paren + 1:].startswith("."):
            receiver = normalize_receiver(symbol[:close_paren + 1])
            method_name = symbol[close_paren + 2:]
    elif "." in symbol:
        receiver, method_name = symbol.rsplit(".", 1)
        receiver = normalize_receiver(receiver)

    complexities[(filename, receiver, method_name)] = max(
        complexity,
        complexities.get((filename, receiver, method_name), 0),
    )

total_complexity = 0
for package in root.findall("./packages/package"):
    package_complexity = 0
    for class_node in package.findall("./classes/class"):
        class_complexity = 0
        class_filename = class_node.get("filename", "").replace("\\", "/").removeprefix("./")
        class_receiver = normalize_receiver(class_node.get("name", ""))
        if class_receiver == "-":
            class_receiver = ""
        for method in class_node.findall("./methods/method"):
            method_name = method.get("name", "")
            complexity = complexities.get((class_filename, class_receiver, method_name), 0)
            method.set("complexity", str(complexity))
            class_complexity += complexity
        class_node.set("complexity", str(class_complexity))
        package_complexity += class_complexity
    package.set("complexity", str(package_complexity))
    total_complexity += package_complexity

root.set("complexity", str(total_complexity))
tree.write(output, encoding="utf-8", xml_declaration=True)
PY

echo "GO_METRICS_REPORT=$OUTPUT"
