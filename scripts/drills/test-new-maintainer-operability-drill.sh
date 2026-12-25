#!/usr/bin/env bash
set -euo pipefail

unset CDPATH GIT_DIR GIT_WORK_TREE
source_dir="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
tmp="$(mktemp -d)"
trap 'rm -rf -- "$tmp"' EXIT
root="$tmp/checkout with spaces"
drill="scripts/drills/new_maintainer_operability_drill.sh"
mkdir -p "$root/scripts/drills" "$root/file-engine/scripts" "$tmp/elsewhere"
cp "$source_dir/new_maintainer_operability_drill.sh" "$root/$drill"

# Only the wrapper is real. Even --full must run entirely against stand-ins.
children=(
  file-engine/scripts/dev.sh
  scripts/drills/production_deployment_hardening.sh
  scripts/drills/rotate-secrets-drill.sh
  scripts/drills/restore-scan-dlq-drill.sh
)
for child in "${children[@]}"; do
  cat >"$root/$child" <<'STUB'
#!/usr/bin/env bash
set -eu
[[ "$(pwd -P)" == "$(cd -- "$EXPECTED_ROOT" && pwd -P)" ]] || exit 99
printf '%s\n' "$0" "$@" >>"$CALLS"
if [[ "$0" == "$FAIL_CHILD" ]]; then exit 23; fi
STUB
  chmod +x "$root/$child"
done

export EXPECTED_ROOT="$root" CALLS="$tmp/calls" FAIL_CHILD=""
marker=NEW_MAINTAINER_OPERABILITY_DRILL_OK
rotate=./scripts/drills/rotate-secrets-drill.sh
restore=./scripts/drills/restore-scan-dlq-drill.sh

check_dry_run() {
  : >"$CALLS"
  (cd "$1" && "$2") >"$tmp/output"
  diff -u <(printf '%s\n' "$rotate" "$restore") "$CALLS"
  grep -Fxq "$marker" "$tmp/output"
}

# A source archive, a Git checkout, a nested caller and a different repository.
check_dry_run "$tmp/elsewhere" "$root/$drill"
git init -q "$root"
check_dry_run "$root" "./$drill"
check_dry_run "$root/scripts" "./drills/new_maintainer_operability_drill.sh"
git init -q "$tmp/elsewhere"
check_dry_run "$tmp/elsewhere" "$root/$drill"

: >"$CALLS"
(cd "$root" && "./$drill" --full) >"$tmp/output"
diff -u <(printf '%s\n' ./file-engine/scripts/dev.sh ./scripts/drills/production_deployment_hardening.sh \
  "$rotate" --apply "$restore" --apply) "$CALLS"
grep -Fxq "$marker" "$tmp/output"

# Propagate the first failure without calling the next drill or claiming success.
: >"$CALLS"
status=0
(cd "$root" && FAIL_CHILD="$rotate" "./$drill") >"$tmp/output" || status=$?
[[ "$status" == 23 ]]
diff -u <(printf '%s\n' "$rotate") "$CALLS"
if grep -Fq "$marker" "$tmp/output"; then
  echo "Unexpected success after a child failed" >&2
  exit 1
fi
echo "MAINTAINER_DRILL_REGRESSION_OK"
