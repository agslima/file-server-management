#!/usr/bin/env bash
set -euo pipefail

failures=0

fail() {
  echo "::error::$1"
  failures=$((failures + 1))
}

require_success() {
  local name="$1"
  local result="$2"
  if [[ "$result" != "success" ]]; then
    fail "$name must succeed; observed result=${result:-missing}"
  fi
}

require_if_applicable() {
  local name="$1"
  local applicable="$2"
  local result="$3"

  if [[ "$applicable" == "true" ]]; then
    require_success "$name" "$result"
    return
  fi

  case "$result" in
    success|skipped) ;;
    *) fail "$name is not applicable but returned unexpected result=${result:-missing}" ;;
  esac
}

is_true() {
  [[ "${1:-false}" == "true" ]]
}

CHANGED_BACKEND="${CHANGED_BACKEND:-false}"
CHANGED_FRONTEND="${CHANGED_FRONTEND:-false}"
CHANGED_FILE_ENGINE="${CHANGED_FILE_ENGINE:-false}"
CHANGED_INFRA="${CHANGED_INFRA:-false}"
CHANGED_AUTHZ="${CHANGED_AUTHZ:-false}"
CHANGED_MONITORING="${CHANGED_MONITORING:-false}"
CHANGED_LEDGER="${CHANGED_LEDGER:-false}"
CHANGED_VERIFICATION_POLICY="${CHANGED_VERIFICATION_POLICY:-false}"

require_success "Change Detection" "${CHANGES_RESULT:-missing}"
require_success "Doc Drift Check" "${DOC_DRIFT_RESULT:-missing}"
require_success "Pre-E2E Gate" "${PRE_E2E_RESULT:-missing}"
require_if_applicable "Verification Policy Validation" "$CHANGED_VERIFICATION_POLICY" "${VERIFICATION_POLICY_RESULT:-missing}"

require_if_applicable "Test Backend" "$CHANGED_BACKEND" "${BACKEND_RESULT:-missing}"
require_if_applicable "Lint Backend" "$CHANGED_BACKEND" "${LINT_BACKEND_RESULT:-missing}"
require_if_applicable "Test Frontend" "$CHANGED_FRONTEND" "${FRONTEND_RESULT:-missing}"
require_if_applicable "File Engine Go Checks" "$CHANGED_FILE_ENGINE" "${FILE_ENGINE_RESULT:-missing}"

coverage_required=false
if is_true "$CHANGED_FILE_ENGINE" && [[ "${PR_AUTHOR_TYPE:-User}" != "Bot" ]]; then
  coverage_required=true
fi
require_if_applicable "File Engine Coverage" "$coverage_required" "${COVERAGE_RESULT:-missing}"

lint_go_required=false
if is_true "$CHANGED_FILE_ENGINE" || is_true "$CHANGED_INFRA"; then
  lint_go_required=true
fi
require_if_applicable "Lint Go code" "$lint_go_required" "${LINT_GO_RESULT:-missing}"

require_if_applicable "Security ownership metadata" "$CHANGED_AUTHZ" "${SECURITY_METADATA_RESULT:-missing}"
require_if_applicable "Platform ownership metadata" "$CHANGED_MONITORING" "${PLATFORM_METADATA_RESULT:-missing}"

sustainability_required=false
if is_true "$CHANGED_INFRA" || is_true "$CHANGED_MONITORING"; then
  sustainability_required=true
fi
require_if_applicable "Sustainability metrics" "$sustainability_required" "${SUSTAINABILITY_RESULT:-missing}"

ledger_required=false
if is_true "$CHANGED_LEDGER" || is_true "$CHANGED_BACKEND" || is_true "$CHANGED_FILE_ENGINE" || is_true "$CHANGED_INFRA"; then
  ledger_required=true
fi
require_if_applicable "Ledger Baseline Gate" "$ledger_required" "${LEDGER_RESULT:-missing}"

e2e_required=false
if is_true "$CHANGED_BACKEND" || is_true "$CHANGED_FILE_ENGINE" || is_true "$CHANGED_INFRA"; then
  e2e_required=true
fi
require_if_applicable "CL-020 Docker E2E" "$e2e_required" "${CL020_E2E_RESULT:-missing}"
require_if_applicable "Upload Lifecycle E2E" "$e2e_required" "${UPLOAD_E2E_RESULT:-missing}"
require_if_applicable "OIDC Profile E2E" "$e2e_required" "${OIDC_E2E_RESULT:-missing}"

if (( failures > 0 )); then
  echo "::error::PR Merge Gate failed with ${failures} unmet requirement(s)."
  exit 1
fi

echo "PR Merge Gate passed: all always-on and path-applicable CI checks succeeded."
