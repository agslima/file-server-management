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

# Note: Remove -ignore-non-code-lines if you want raw block-line parity with default gocover-cobertura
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


def normalize_receiver(receiver: str) -> str:
    receiver = receiver.strip()
    if receiver.startswith("(") and receiver.endswith(")"):
        receiver = receiver[1:-1]
    return receiver.removeprefix("*").strip()


complexities: dict[tuple[str, str, str], int] = {}
record_re = re.compile(r"^(\d+)\s+\S+\s+(.+?)\s+([^:\s]+):(\d+):(\d+)$")

proc = subprocess.run(
    [gocyclo, "."],
    check=True,
    capture_output=True,
    text=True,
)

for line in proc.stdout.splitlines():
    match = record_re.match(line)
    if not match:
        continue

    complexity = int(match.group(1))
    function = match.group(2)
    filename = match.group(3).replace("\\", "/").removeprefix("./")

    symbol = function.rsplit(None, 1)[-1]
    receiver = ""
    method_name = symbol

    if symbol.startswith("("):
        close_paren = symbol.find(")")
        if close_paren >= 0 and symbol[close_paren + 1 :].startswith("."):
            receiver = normalize_receiver(symbol[: close_paren + 1])
            method_name = symbol[close_paren + 2 :]
    elif "." in symbol:
        receiver, method_name = symbol.rsplit(".", 1)
        receiver = normalize_receiver(receiver)

    # Strip anonymous closure suffixes (e.g., HandleRequest.func1 -> HandleRequest)
    base_method = method_name.split(".func", 1)[0]

    key = (filename, receiver, base_method)
    complexities[key] = complexities.get(key, 0) + complexity

total_complexity = 0
for package in root.findall("./packages/package"):
    package_complexity = 0
    for class_node in package.findall("./classes/class"):
        class_complexity = 0
        class_filename = (
            class_node.get("filename", "").replace("\\", "/").removeprefix("./")
        )
        class_receiver = normalize_receiver(class_node.get("name", ""))
        if class_receiver == "-":
            class_receiver = ""

        for method in class_node.findall("./methods/method"):
            method_name = method.get("name", "")
            complexity = complexities.get(
                (class_filename, class_receiver, method_name), 0
            )
            method.set("complexity", str(complexity))
            class_complexity += complexity

        class_node.set("complexity", str(class_complexity))
        package_complexity += class_complexity

    package.set("complexity", str(package_complexity))
    total_complexity += package_complexity

root.set("complexity", str(total_complexity))

# Format nicely and preserve standard Cobertura XML header + DOCTYPE
ET.indent(tree, space="  ")
xml_body = ET.tostring(root, encoding="unicode")
header = (
    '<?xml version="1.0" encoding="UTF-8"?>\n'
    '<!DOCTYPE coverage SYSTEM "http://cobertura.sourceforge.net/xml/coverage-04.dtd">\n'
)
output.write_text(header + xml_body + "\n", encoding="utf-8")
PY

echo "GO_METRICS_REPORT=$OUTPUT"
