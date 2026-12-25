#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." >/dev/null 2>&1 && pwd)"
GATE="$ROOT_DIR/scripts/governance/pr-merge-gate.sh"

base_env=(
  CHANGES_RESULT=success
  DOC_DRIFT_RESULT=success
  PRE_E2E_RESULT=success
  BACKEND_RESULT=skipped
  LINT_BACKEND_RESULT=skipped
  FRONTEND_RESULT=skipped
  FILE_ENGINE_RESULT=skipped
  COVERAGE_RESULT=skipped
  LINT_GO_RESULT=skipped
  SECURITY_METADATA_RESULT=skipped
  PLATFORM_METADATA_RESULT=skipped
  SUSTAINABILITY_RESULT=skipped
  LEDGER_RESULT=skipped
  CL020_E2E_RESULT=skipped
  UPLOAD_E2E_RESULT=skipped
  OIDC_E2E_RESULT=skipped
  VERIFICATION_POLICY_RESULT=skipped
  PR_AUTHOR_TYPE=User
)

run_gate() {
  local -a gate_env=("PATH=$PATH" "${base_env[@]}")
  local assignment key i

  # Replace defaults and earlier overrides before invoking env.
  for assignment in "$@"; do
    key=${assignment%%=*}
    for i in "${!gate_env[@]}"; do
      if [[ ${gate_env[i]%%=*} == "$key" ]]; then
        gate_env[i]="$assignment"
        continue 2
      fi
    done
    gate_env+=("$assignment")
  done

  env -i "${gate_env[@]}" bash "$GATE"
}

assert_exit() {
  local expected="$1"
  local name="$2"
  shift 2
  local actual=0

  if run_gate "$@" >/dev/null 2>&1; then
    actual=0
  else
    actual=$?
  fi

  if [[ "$actual" -ne "$expected" ]]; then
    echo "FAIL: $name expected exit $expected, observed $actual" >&2
    exit 1
  fi
  echo "PASS: $name"
}

# Documentation-only PR: path-scoped code jobs may be skipped.
assert_exit 0 "documentation-only PR" \
  CHANGED_BACKEND=false CHANGED_FRONTEND=false CHANGED_FILE_ENGINE=false \
  CHANGED_INFRA=false CHANGED_AUTHZ=false CHANGED_MONITORING=false CHANGED_LEDGER=false

# Exercise each group in isolation. All other path-scoped results stay skipped.
assert_group_checks() {
  local group="$1"
  shift
  local result
  local -a passing=("CHANGED_${group}=true")
  for result in "$@"; do
    passing+=("${result}=success")
  done
  assert_exit 0 "$group only" "${passing[@]}"
  for result in "$@"; do
    assert_exit 1 "$group requires $result" "${passing[@]}" "${result}=skipped"
  done
}

integration_checks=(LEDGER_RESULT CL020_E2E_RESULT UPLOAD_E2E_RESULT OIDC_E2E_RESULT)
assert_group_checks BACKEND BACKEND_RESULT LINT_BACKEND_RESULT "${integration_checks[@]}"
assert_group_checks FRONTEND FRONTEND_RESULT
assert_group_checks FILE_ENGINE FILE_ENGINE_RESULT COVERAGE_RESULT LINT_GO_RESULT "${integration_checks[@]}"
assert_group_checks INFRA LINT_GO_RESULT SUSTAINABILITY_RESULT "${integration_checks[@]}"
assert_group_checks AUTHZ SECURITY_METADATA_RESULT
assert_group_checks MONITORING PLATFORM_METADATA_RESULT SUSTAINABILITY_RESULT
assert_group_checks LEDGER LEDGER_RESULT

# Bot-authored File Engine PRs are exempt from coverage only.
assert_exit 0 "bot File Engine PR coverage exemption" \
  CHANGED_FILE_ENGINE=true PR_AUTHOR_TYPE=Bot FILE_ENGINE_RESULT=success \
  COVERAGE_RESULT=skipped LINT_GO_RESULT=success LEDGER_RESULT=success \
  CL020_E2E_RESULT=success UPLOAD_E2E_RESULT=success OIDC_E2E_RESULT=success

# An applicable validation must succeed; an unrelated PR may also accept a skip.
for result in success skipped failure cancelled ""; do
  applicable_exit=1
  unrelated_exit=1
  case "$result" in
    success) applicable_exit=0; unrelated_exit=0 ;;
    skipped) unrelated_exit=0 ;;
    failure|cancelled|"") ;;
    *)
      echo "Unexpected result: '$result'" >&2
      exit 1
      ;;
  esac

  assert_exit "$applicable_exit" "policy change with validation result=${result:-missing}" \
    CHANGED_VERIFICATION_POLICY=true "VERIFICATION_POLICY_RESULT=$result"
  assert_exit "$unrelated_exit" "unrelated PR with validation result=${result:-missing}" \
    CHANGED_VERIFICATION_POLICY=false "VERIFICATION_POLICY_RESULT=$result"
done

# Always-on documentation governance cannot be skipped or failed.
assert_exit 1 "Doc Drift Check failure" \
  DOC_DRIFT_RESULT=failure

echo "PR_MERGE_GATE_SELF_TEST_OK"
