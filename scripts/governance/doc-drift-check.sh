#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" >/dev/null 2>&1 && pwd)"
ROOT_DIR="${DOC_DRIFT_ROOT:-$(cd -- "$SCRIPT_DIR/../.." >/dev/null 2>&1 && pwd)}"

DOC_FILES=(
  "README.md"
  "AGENTS.md"
  "backend/AGENTS.md"
  "file-engine/AGENTS.md"
  "docs/README.md"
  "docs/setup.md"
  "docs/contributors.md"
  "docs/governance.md"
  "docs/branch-protection-mapping.md"
  "docs/capability-ledger.md"
)

if [[ -d "$ROOT_DIR/docs/verification" ]]; then
  while IFS= read -r verification_file; do
    DOC_FILES+=("${verification_file#"$ROOT_DIR"/}")
  done < <(find "$ROOT_DIR/docs/verification" -type f -name '*.md' -print | sort)
fi

if [[ -d "$ROOT_DIR/docs/adr" ]]; then
  while IFS= read -r adr_file; do
    DOC_FILES+=("${adr_file#"$ROOT_DIR"/}")
  done < <(find "$ROOT_DIR/docs/adr" -maxdepth 1 -type f -name '*.md' -print | sort)
fi

fail=0

report_failure() {
  echo "$1" >&2
  fail=1
}

check_link() {
  local doc_file="$1"
  local doc_dir="$2"
  local link="$3"

  link="${link#<}"
  link="${link%>}"
  link="${link%%#*}"
  link="${link%%\?*}"
  link="${link%% *}"

  [[ -z "$link" ]] && return 0
  [[ "$link" == \#* ]] && return 0
  [[ "$link" == //* ]] && return 0

  local target
  case "$link" in
    http://*|https://*|mailto:|mailto:*|tel:*)
      return 0
      ;;
    /*)
      target="$ROOT_DIR/${link#/}"
      ;;
    *)
      target="$doc_dir/$link"
      ;;
  esac

  if [[ ! -e "$target" ]]; then
    report_failure "$doc_file: broken local link -> $link"
  fi
}

check_document_links() {
  local doc="$1"
  local doc_path="$ROOT_DIR/$doc"
  local doc_dir
  doc_dir="$(cd -- "$(dirname -- "$doc_path")" >/dev/null 2>&1 && pwd)"

  local match link
  while IFS= read -r match; do
    link="${match#*](}"
    link="${link%)}"
    check_link "$doc" "$doc_dir" "$link"
  done < <(grep -oE '\[[^]]+\]\([^)]*\)' "$doc_path" || true)
}

check_script_references() {
  local doc="$1"
  local doc_path="$ROOT_DIR/$doc"
  local current_dir=""
  local line ref target ref_dir prefix next_dir
  local in_fence=0
  local -r backend_dir="backend"
  local -r file_engine_dir="file-engine"

  if [[ "$doc" == file-engine/* ]]; then
    current_dir="$file_engine_dir"
  fi

  while IFS= read -r line; do
    if [[ "$line" == *'```'* ]]; then
      in_fence=$((1 - in_fence))
      current_dir=""
      continue
    fi

    while IFS= read -r ref; do
      # Resolve each inline command from the working directory established
      # before that reference, rather than from a later `cd` on the same line.
      prefix="${line%%"$ref"*}"
      ref_dir="$current_dir"
      if [[ "$prefix" =~ cd[[:space:]]+file-engine ]]; then
        ref_dir="$file_engine_dir"
      fi
      if [[ "$prefix" =~ cd[[:space:]]+backend ]]; then
        ref_dir="$backend_dir"
      fi
      if [[ "$prefix" =~ cd[[:space:]]+\.\./backend ]]; then
        ref_dir="$backend_dir"
      fi
      if [[ "$prefix" =~ cd[[:space:]]+\.\./file-engine ]]; then
        ref_dir="$file_engine_dir"
      fi
      if [[ "$prefix" =~ cd[[:space:]]+\.\.([[:space:]]|$) ]]; then
        ref_dir=""
      fi
      if [[ "$prefix" == *"docker compose run"* && "$prefix" == *" backend"* ]]; then
        ref_dir="$backend_dir"
      fi

      case "$ref" in
        ./file-engine/*|file-engine/*)
          target="$ROOT_DIR/${ref#./}"
          ;;
        ../scripts/*)
          target="$ROOT_DIR/${ref#../}"
          ;;
        ./backend/*|backend/*)
          target="$ROOT_DIR/${ref#./}"
          ;;
        ./scripts/*|scripts/*)
          if [[ -n "$ref_dir" ]]; then
            target="$ROOT_DIR/$ref_dir/${ref#./}"
          else
            target="$ROOT_DIR/${ref#./}"
          fi
          ;;
        *)
          continue
          ;;
      esac

      if [[ ! -f "$target" ]]; then
        report_failure "$doc: documented script does not exist -> $ref (resolved to ${target#"$ROOT_DIR"/})"
      fi
    done < <(grep -oE '(\./|\.\./)?(scripts|file-engine/scripts|backend/scripts)/[A-Za-z0-9_./-]+\.sh' <<< "$line" || true)

    # In fenced shell examples, a `cd` applies to following lines. Markdown
    # tables and prose are independent commands and do not change this state.
    if [[ "$in_fence" -eq 1 ]]; then
      next_dir="$current_dir"
      if [[ "$line" =~ cd[[:space:]]+file-engine ]]; then next_dir="$file_engine_dir"; fi
      if [[ "$line" =~ cd[[:space:]]+backend ]]; then next_dir="$backend_dir"; fi
      if [[ "$line" =~ cd[[:space:]]+\.\./backend ]]; then next_dir="$backend_dir"; fi
      if [[ "$line" =~ cd[[:space:]]+\.\./file-engine ]]; then next_dir="$file_engine_dir"; fi
      if [[ "$line" =~ cd[[:space:]]+\.\.([[:space:]]|$) ]]; then next_dir=""; fi
      current_dir="$next_dir"
    fi
  done < "$doc_path"
}

for doc in "${DOC_FILES[@]}"; do
  if [[ ! -f "$ROOT_DIR/$doc" ]]; then
    report_failure "missing governance document: $doc"
    continue
  fi
  check_document_links "$doc"
  check_script_references "$doc"
done

check_agent_precedence() {
  local root_agents="$ROOT_DIR/AGENTS.md"
  local backend_agents="$ROOT_DIR/backend/AGENTS.md"
  local engine_agents="$ROOT_DIR/file-engine/AGENTS.md"

  for guide in "$backend_agents" "$engine_agents"; do
    [[ -f "$guide" ]] || report_failure "missing scoped agent guide: ${guide#"$ROOT_DIR"/}"
    if [[ -f "$guide" ]] && ! grep -Fq 'repository-root `AGENTS.md` applies' "$guide"; then
      report_failure "${guide#"$ROOT_DIR"/}: must state that root AGENTS.md applies"
    fi
    if [[ -f "$guide" ]] && ! grep -Fq 'nearest scoped guide' "$guide"; then
      report_failure "${guide#"$ROOT_DIR"/}: must define nearest-scoped-guide precedence"
    fi
  done

  for ref in 'backend/AGENTS.md' 'file-engine/AGENTS.md'; do
    grep -Fq "$ref" "$root_agents" || report_failure "AGENTS.md: missing current scoped guide reference $ref"
  done

  if grep -Fq 'frontend/AGENTS.md' "$root_agents" && [[ ! -f "$ROOT_DIR/frontend/AGENTS.md" ]]; then
    report_failure "AGENTS.md: references nonexistent frontend/AGENTS.md"
  fi
}

check_adr_statuses() {
  local adr status count
  local allowed='^(Proposed|Accepted|Superseded|Deprecated)$'

  for adr in "$ROOT_DIR"/docs/adr/*.md; do
    [[ -f "$adr" ]] || continue
    count="$(grep -cE '^- Status: ' "$adr" || true)"
    if [[ "$count" -ne 1 ]]; then
      report_failure "${adr#"$ROOT_DIR"/}: expected exactly one '- Status:' field, found $count"
      continue
    fi
    status="$(sed -nE 's/^- Status: (.+)$/\1/p' "$adr")"
    if [[ ! "$status" =~ $allowed ]]; then
      report_failure "${adr#"$ROOT_DIR"/}: unsupported ADR status '$status'"
    fi
  done

  if ! grep -Fq 'ADR status records the lifecycle of the decision, not the implementation status' "$ROOT_DIR/docs/adr/0001-adr-process.md"; then
    report_failure "docs/adr/0001-adr-process.md: missing decision-vs-implementation status rule"
  fi
}

check_agent_precedence
check_adr_statuses

if [[ "${DOC_DRIFT_SKIP_GENERATED:-0}" != "1" ]]; then
  "$ROOT_DIR/scripts/generate-doc-artifacts.sh" >/tmp/doc_artifacts_generate.log
  generated_docs=(
    docs/generated/endpoint-inventory.md
    docs/generated/route-maturity-matrix.md
    docs/generated/dashboard-references.md
    docs/generated/sdk-examples.md
    docs/generated/policy-schema.md
  )
  if ! git -C "$ROOT_DIR" diff --quiet -- "${generated_docs[@]}"; then
    report_failure "generated documentation drift detected; run ./scripts/generate-doc-artifacts.sh"
  fi
fi

if [[ "$fail" -ne 0 ]]; then
  echo "doc drift check failed"
  exit 1
fi

echo "doc drift check passed"
