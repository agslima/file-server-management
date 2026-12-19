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
  env -i "PATH=$PATH" "${base_env[@]}" "$@" bash "$GATE"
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

# Ledger-only PR: the ledger baseline becomes mandatory.
assert_exit 0 "ledger-only PR" \
  CHANGED_LEDGER=true LEDGER_RESULT=success

# Backend PR: backend checks, ledger baseline, and all E2Es are mandatory.
assert_exit 0 "backend PR" \
  CHANGED_BACKEND=true BACKEND_RESULT=success LINT_BACKEND_RESULT=success \
  LEDGER_RESULT=success CL020_E2E_RESULT=success \
  UPLOAD_E2E_RESULT=success OIDC_E2E_RESULT=success

# A skipped applicable backend check must fail the aggregate.
assert_exit 1 "applicable backend check unexpectedly skipped" \
  CHANGED_BACKEND=true BACKEND_RESULT=skipped LINT_BACKEND_RESULT=success \
  LEDGER_RESULT=success CL020_E2E_RESULT=success \
  UPLOAD_E2E_RESULT=success OIDC_E2E_RESULT=success

# File Engine PR: all applicable checks, including all three E2Es, are mandatory.
assert_exit 1 "applicable OIDC E2E unexpectedly skipped" \
  CHANGED_FILE_ENGINE=true FILE_ENGINE_RESULT=success COVERAGE_RESULT=success \
  LINT_GO_RESULT=success LEDGER_RESULT=success CL020_E2E_RESULT=success \
  UPLOAD_E2E_RESULT=success OIDC_E2E_RESULT=skipped

# Bot-authored File Engine PRs are exempt from coverage only.
assert_exit 0 "bot File Engine PR coverage exemption" \
  CHANGED_FILE_ENGINE=true PR_AUTHOR_TYPE=Bot FILE_ENGINE_RESULT=success \
  COVERAGE_RESULT=skipped LINT_GO_RESULT=success LEDGER_RESULT=success \
  CL020_E2E_RESULT=success UPLOAD_E2E_RESULT=success OIDC_E2E_RESULT=success

# Verification policy validation is skipped for unrelated changes.
assert_exit 0 "unrelated PR may skip verification policy validation" \
  CHANGED_VERIFICATION_POLICY=false VERIFICATION_POLICY_RESULT=skipped

# Planner, verification-policy, and ruleset changes require the targeted validation.
assert_exit 0 "verification policy change requires successful targeted validation" \
  CHANGED_VERIFICATION_POLICY=true VERIFICATION_POLICY_RESULT=success

assert_exit 1 "applicable verification policy validation unexpectedly skipped" \
  CHANGED_VERIFICATION_POLICY=true VERIFICATION_POLICY_RESULT=skipped

assert_exit 1 "applicable verification policy validation failed" \
  CHANGED_VERIFICATION_POLICY=true VERIFICATION_POLICY_RESULT=failure

assert_exit 0 "unrelated PR may report successful verification policy validation" \
  CHANGED_VERIFICATION_POLICY=false VERIFICATION_POLICY_RESULT=success

assert_exit 1 "unrelated PR rejects a failed verification policy job" \
  CHANGED_VERIFICATION_POLICY=false VERIFICATION_POLICY_RESULT=failure

assert_exit 1 "applicable verification policy validation cancelled" \
  CHANGED_VERIFICATION_POLICY=true VERIFICATION_POLICY_RESULT=cancelled

assert_exit 1 "applicable verification policy result is missing from workflow inputs" \
  CHANGED_VERIFICATION_POLICY=true VERIFICATION_POLICY_RESULT=

# Always-on documentation governance cannot be skipped or failed.
assert_exit 1 "Doc Drift Check failure" \
  DOC_DRIFT_RESULT=failure

echo "PR_MERGE_GATE_SELF_TEST_OK"
