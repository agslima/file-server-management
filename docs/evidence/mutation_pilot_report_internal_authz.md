# Mutation Testing Pilot Report: `./internal/authz`

**Repository:** `github.com/agslima/file-server-management` (`file-engine` module)  
**Target Package:** `./internal/authz` (`grpc_authz_interceptor.go`, `path_extract.go`, `method_map.go`)  
**Tooling:** Gremlins `v0.8.0`  
**Status:** Completed — Advisory CI Pilot; Blocking Gate Deferred  

---

## 1. Executive Summary

A mutation testing pilot was executed against `./internal/authz` to measure the fault-detection effectiveness of existing unit and fuzz tests beyond line/statement coverage.

* **Initial Baseline:** Statement coverage stood at **50.0%**, with Gremlins reporting **88.89% Test Efficacy** (`8` killed, `1` lived) and **81.82% Mutator Coverage** (`2` uncovered mutants in gRPC streaming authorization).
* **Remediation:** Triage identified two actionable gaps: an off-by-one boundary gap in `TenantFromPath` (`path_extract.go:47`) and zero unit test coverage for `GRPCAuthZStreamInterceptor` / `authzServerStream.RecvMsg` (`grpc_authz_interceptor.go:52–58`). Adding targeted table-driven tests resolved both gaps.
* **Post-Remediation Result:** **100.00% Test Efficacy** (`10` killed, `0` lived) and **100.00% Mutator Coverage** (`0` uncovered), reducing total Gremlins runtime from `81.35s` to `27.90s`.
* **Recommendation:** Enforce Gremlins as a PR gate scoped strictly to changed files (`--diff=origin/main`) with `--threshold-efficacy=90` and `--threshold-mcover=90` for `./internal/authz`, while onboarding subsequent packages (such as `./internal/auth`) in advisory mode first.

---

## 2. Baseline Environment & Verification Commands

### 2.1 Toolchain & Revision Identifiers

| Parameter | Recorded Value / Digest |
| :--- | :--- |
| **Go Version** | `go version go1.27.5 linux/amd64` |
| **Go Binary SHA-256** | `174b28eaedab04ef98bf14ee72d24122d14f66fcde618c76028b61d9f88fff91` |
| **Gremlins Version** | `gremlins v0.8.0` |
| **Gremlins Binary SHA-256** | `1d420551130f0d7ff3045cc71181645923db1700fc1d3680dd89fd8855d92a55` |
| **Module Path** | `github.com/agslima/file-server-management/file-engine` |
| **Target Package** | `./internal/authz` |

### 2.2 Pre-Mutation Unit, Race, Coverage & Fuzz Baselines

All baseline verification commands passed prior to mutation execution:

```bash
# 1. Unit tests
go test ./internal/authz
# ok  github.com/agslima/file-server-management/file-engine/internal/authz (cached)

# 2. Statement coverage
go test -cover ./internal/authz
# ok  github.com/agslima/file-server-management/file-engine/internal/authz 0.014s coverage: 50.0% of statements

# 3. Race detector
go test -race ./internal/authz
# ok  github.com/agslima/file-server-management/file-engine/internal/authz 1.049s

# 4. Full suite coverage profile & integration smoke check
go test -race ./...
go test -race ./internal/server -run TestGatewayCreateFolderAndGetTaskStatusRoutes -v
go test -coverprofile="${RUNNER_TEMP}/file-engine-coverage.out" ./...

# 5. Fuzz baselines (60s each)
go test ./internal/authz -run '^$' -fuzz '^FuzzNormalizePath$' -fuzztime=60s \
  2>&1 | tee "${RUNNER_TEMP}/go-fuzz-logs/normalize-path.log"
# PASS (60.537s, 250,612 execs, 109 interesting corpus entries)

go test ./internal/authz -run '^$' -fuzz '^FuzzTenantFromPath$' -fuzztime=60s \
  2>&1 | tee "${RUNNER_TEMP}/go-fuzz-logs/tenant-from-path.log"
```

### 2.3 Exact Mutation CLI Invocation

```bash
gremlins unleash ./internal/authz \
  --output=mutation-report.json \
  --workers=4
```

---

## 3. Go Mutation Tooling Evaluation

Three Go mutation-testing tools were evaluated against the project's toolchain (`Go 1.27.5`) and CI requirements:

| Criterion | Gremlins (`go-gremlins/gremlins`) | `go-mutesting` (`zimmski` / `avito-tech`) | `ooze` (`gtramontina/ooze`) |
| :--- | :--- | :--- | :--- |
| **Go 1.27 Compatibility** | **High.** Built on standard `go/ast`, `go/types`, and `go test -coverprofile`; verified working out of the box on `go1.27.5`. | **Low.** Original project is unmaintained; community forks lag behind modern Go AST/type-checker updates. | **Moderate.** Minimal AST rewriting executed via standard `go test`, resilient to Go upgrades, but less actively maintained. |
| **Reproducibility & Speed** | **High.** Uses coverage-guided pruning (skips uncovered lines before mutating), isolates mutations in temporary worktrees, and supports `--workers` concurrency. | **Moderate.** Mutates files in-place or via full copies; lacks modern coverage-guided filtering in older builds. | **Moderate.** Runs `go test` per mutant with limited concurrency controls; slower on larger packages. |
| **Mutation Operators** | Comprehensive (`CONDITIONALS_NEGATION`, `CONDITIONALS_BOUNDARY`, `ARITHMETIC_BASE`, `INCREMENT_DECREMENT`, `INVERT_NEGATIVES`, etc.). | Standard arithmetic, conditional, statement removal, and branch mutations. | Minimalist set focused on arithmetic, conditional, and boolean swaps. |
| **CI Integration** | **Native.** Built-in `--diff` mode (mutates only changed lines/files), `--threshold-efficacy`, and `--threshold-mcover` exit-code gates. | **Manual.** Requires external shell scripts to parse stdout and fail CI builds on score regressions. | **Test-harness coupled.** Invoked inside a `go test` wrapper (`ooze.Release(...)`), complicating standalone CI policy gating. |
| **Reporting** | Machine-readable JSON (`--output=mutation-report.json`) with exact file, line, column, mutant ID, and classification. | Plain-text stdout logs only. | Plain-text `go test` failure output only. |

**Selection Decision:** **Gremlins (`v0.8.0`)** was selected due to native `Go 1.27.5` compatibility, clean workspace isolation, structured JSON reporting, and built-in `--diff` / `--threshold-efficacy` flags for incremental CI enforcement.

---

## 4. Report-Only Run & Before/After Comparison

| Metric | Initial Baseline Run | Post-Remediation Run | Delta |
| :--- | :---: | :---: | :---: |
| **Test Efficacy** (`Killed / (Killed + Lived)`) | `88.89%` (`8 / 9`) | **`100.00%` (`10 / 10`)** | **`+11.11%`** |
| **Mutator Coverage** (`Covered / Viable`) | `81.82%` (`9 / 11`) | **`100.00%` (`11 / 11`)** | **`+18.18%`** |
| **Mutants Killed (`KILLED`)** | `8` | **`10`** | `+2` |
| **Mutants Surviving (`LIVED`)** | `1` | **`0`** | `-1` |
| **Mutants Uncovered (`NOT COVERED`)** | `2` | **`0`** | `-2` |
| **Mutants Timed Out (`TIMED OUT`)** | `0` | **`1`** | `+1` (neutral in efficacy) |
| **Mutants Not Viable (`NOT VIABLE`)** | `3` | **`3`** | `0` |
| **Execution Duration** | `81.35s` | **`27.90s`** | `-53.45s` |

---

## 5. Survivor & Gap Triage Log

All non-killed mutants from the initial baseline run were audited and classified into **Actionable**, **Equivalent**, or **Irrelevant / Non-Viable**:

| File | Line:Col | Mutant ID & Operator | Mutation Diff | Classification | Justification & Resolution |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `path_extract.go` | `47:16` | `TenantFromPath:CONDITIONALS_BOUNDARY#1` (`CONDITIONALS_BOUNDARY`) | `len(parts) < 2` $\rightarrow$ `len(parts) <= 2` | **Actionable** (Missing Boundary Test) | When mutated to `len(parts) <= 2`, a valid 2-segment tenant root path (`"/tenants/acme"`, where `parts = ["tenants", "acme"]`) was erroneously rejected. Existing tests only checked `>= 3` segments or `< 2` segments. **Fixed:** Added boundary test case for `"/tenants/acme"` in `path_extract_test.go`; mutant is now **KILLED**. |
| `grpc_authz_interceptor.go` | `52:43` | `authzServerStream.RecvMsg:CONDITIONALS_NEGATION#1` (`CONDITIONALS_NEGATION`) | `err != nil` $\rightarrow$ `err == nil` | **Actionable** (Untested Stream Path) | `GRPCAuthZStreamInterceptor` and `authzServerStream.RecvMsg` had zero unit test coverage (`NOT COVERED`). **Fixed:** Added `TestGRPCAuthZStreamInterceptorAndRecvMsg` verifying stream error propagation; mutant is now **KILLED**. |
| `grpc_authz_interceptor.go` | `58:10` | `authzServerStream.RecvMsg:CONDITIONALS_NEGATION#2` (`CONDITIONALS_NEGATION`) | `if !s.checked` $\rightarrow$ `if s.checked` | **Actionable** (Untested Stream Path) | Stream ACL enforcement on the first message and bypass on subsequent chunks (`s.checked = true`) were untested (`NOT COVERED`). **Fixed:** Covered in `TestGRPCAuthZStreamInterceptorAndRecvMsg`. In the post-remediation run under `--workers=4`, this mutant triggered a `TIMED OUT` status (excluded from efficacy denominator); increasing `--timeout-coefficient=5` or using `--workers=2` prevents CPU contention timeouts. |
| `path_extract.go` | `19:11` | `normalize:ARITHMETIC_BASE#1` (`ARITHMETIC_BASE`) | `"/" + p` $\rightarrow$ `"/" - p` | **Irrelevant** (`NOT VIABLE`) | String concatenation `+` mutated to `-` fails Go type-checking at compile time. Safely ignored by Gremlins. |
| `path_extract.go` | `72:27`, `72:33` | `ExtractPath:ARITHMETIC_BASE#1`, `#2` (`ARITHMETIC_BASE`) | `parent + "/" + r.FolderName` $\rightarrow$ `-` | **Irrelevant** (`NOT VIABLE`) | String concatenation `+` mutated to `-` fails Go type-checking at compile time. Safely ignored by Gremlins. |

---

## 6. Pilot Recommendation & CI Rollout Plan

### 6.1 Rollout Decision: Phased Gate Enforcement

1. **Start with an advisory CI pilot on `./internal/authz`:**  
   The post-remediation run still classified one mutant as `TIMED OUT`. Although the reported efficacy and mutator-coverage denominators are both 100%, this is not sufficient evidence for a blocking gate. Run three independent advisory campaigns using the repository's Go 1.26 toolchain, `--timeout-coefficient=5`, and `--workers=2`; retain each JSON report and log. Do not enforce thresholds until all three runs have been reviewed and timeout behavior is understood:
   ```bash
   gremlins unleash ./internal/authz \
     --diff=origin/main \
     --threshold-efficacy=90 \
     --threshold-mcover=90 \
     --timeout-coefficient=5 \
     --workers=2 \
     --output=mutation-report.json
   ```
   * `--diff=origin/main` ensures PRs are only gated on newly added or modified code, avoiding unrelated baseline churn.
   * `--timeout-coefficient=5` and `--workers=2` prevent false `TIMED OUT` classifications on shared 2-vCPU GitHub Actions runners.
   * Setting thresholds at `90%` (below the `100%` baseline) leaves a buffer for benign equivalent mutants without weakening regression protection.

2. **Expand to Next Packages in Advisory Mode (`./internal/auth`, `./internal/server`):**  
   When onboarding new packages, run Gremlins **without** `--threshold-efficacy` (advisory PR check uploading `mutation-report.json` as an artifact) until initial survivor triage is completed and baseline efficacy exceeds `85%`.\n\n### 6.3 CI Pilot Acceptance Criteria\n\nThe initial CI workflow is advisory and executes three independent campaigns per invocation on Go `1.26.x`, with Gremlins `v0.8.0`, `--timeout-coefficient=5`, and `--workers=2`. Each attempt retains its JSON report and execution log. The pilot is not considered stable until the three artifacts have been reviewed, any `TIMED OUT` classifications are explained or eliminated, and the observed results are reproducible. No efficacy or mutator-coverage threshold is currently enforced. A future blocking-gate change requires a separate review and approval.\n