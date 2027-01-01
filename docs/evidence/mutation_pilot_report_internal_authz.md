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
* **Recommendation:** Keep the `./internal/authz` mutation workflow advisory and non-blocking. The three repeated CI campaigns now provide a reproducible scoped baseline, but this evidence alone does not justify a required PR gate or thresholds. Any future enforcement must be proposed and reviewed separately, with explicit treatment of viable, non-viable, uncovered, lived, and timed-out mutants.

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
# ok  github.com/agslima/file-server-management/file-engine/internal/authz 0.014s coverage: 79.4% of statements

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

### 6.1 Rollout Decision: Advisory Baseline; Blocking Gate Deferred

The authorization mutation pilot remains **advisory and non-blocking**. Three independent CI campaigns have now completed with identical classifications and no timeouts. This is sufficient to establish a repeatable baseline for the scoped package, but not to justify making mutation analysis a required merge check.

* Keep the full-package campaign on `./internal/authz`; do not introduce efficacy or mutator-coverage thresholds in this phase.
* Retain each attempt's JSON report, execution log, and step outcome as a 30-day workflow artifact.
* Treat `NOT VIABLE` separately from `TIMED OUT`: non-viable mutants fail compilation and are excluded from the viable-mutant denominator; a timeout is an unresolved execution classification and must not be silently treated as killed.
* Any future blocking gate requires a separate policy decision and review. That proposal must address changed-line selection, baseline drift, timeout policy, non-viable mutants, runtime/cost, and the required-check rollout.

### 6.2 Reproducible CI Campaign Results

**GitHub Actions run:** `49167806272`  
**Scope:** `file-engine/internal/authz`  
**Workflow:** `.github/workflows/go-mutation-authz.yml`  
**Artifacts:** `authz-mutation-pilot-49167806272-attempt-1`, `authz-mutation-pilot-49167806272-attempt-2`, and `authz-mutation-pilot-49167806272-attempt-3`.

All three independently executed campaigns produced the same result:

| Classification / metric | Each of the three attempts |
| :--- | :---: |
| Mutants generated | 14 |
| Killed | 11 |
| Lived | 0 |
| Not covered | 0 |
| Timed out | 0 |
| Not viable | 3 |
| Test efficacy | 100% |
| Mutator coverage | 100% |

The three `NOT VIABLE` mutants were compile-invalid mutations; they are not surviving mutants and are distinct from `TIMED OUT`. All three attempts completed and retained their reports and logs. This supersedes the earlier single post-remediation run's one timeout for the purpose of describing the repeated CI baseline; the historical single-run result remains part of the investigation record above.

**Assurance boundary:** these results apply only to the generated mutations in `./internal/authz` under this Gremlins/toolchain configuration. They do not establish mutation adequacy for other packages, filesystem confinement, distributed idempotency, or formal invariant conformance. The workflow remains advisory.

### 6.3 AuthZ CI pilot acceptance criteria

The AuthZ job is advisory and runs three independent campaigns per invocation on Go `1.27.5` for Gremlins (the application module remains Go `1.26.0`), with Gremlins `v0.8.0`, `--timeout-coefficient=5`, and `--workers=2`. Each attempt retains its JSON report and execution log. The reviewed run recorded three identical results with no timed-out or uncovered mutants. No efficacy or mutator-coverage threshold is currently enforced. A future blocking-gate change requires a separate review and approval.

### 6.4 Shared workflow

The existing workflow now defines separate `mutation-authz` and
`mutation-auth` jobs. Only [Auth](mutation_pilot_report_internal_auth.md)
provisions PostgreSQL. Run `49167806272` and its artifact names above refer
to the original AuthZ workflow. The expanded workflow has subsequent hosted evidence (below). See [evidence operations](../verification/evidence-operations.md)
for artifact names and interpretation. The [local validation record](mutation_pilot_report_internal_auth.md#shared-workflow-local-validation)
includes the inconclusive third AuthZ attempt and its retry.

## Stage 6F — repeated hosted campaign evidence (2026-12-31)

The original reports above are historical baselines. During reconciliation, all twelve source artifact ZIPs across [run 52444763825](https://github.com/agslima/file-server-management/actions/runs/52444763825) (PR #536, tested merge `bdaedcf0830d58a349f9e7d575d2664557cc5354`) and [run 52906991212](https://github.com/agslima/file-server-management/actions/runs/52906991212) (PR #548, tested merge `176350a8771c4fcaf64c4709bc52f86ceeb784b8`) were downloaded, checked for archive integrity and inspected. Each full run contains three attempts per package. All installation, prerequisite and mutation outcomes succeeded; no timed-out, skipped, errored or lived mutations. Gremlins v0.8.0; no threshold or new mandatory context. Results apply to the tested revisions and generated operators, not all authorization behavior.

| Package | Classified records per attempt | Killed | NOT COVERED | NOT VIABLE | Test efficacy | Mutator coverage |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Auth | 83 | 80 | 0 | 3 | 100% | 100% |
| AuthZ | 20 | 16 | 1 | 3 | 100% | 94.117647% |

Artifact IDs (attempts 1–3, respectively) are retained for precise retrieval:

| Run | Auth | AuthZ |
| --- | --- | --- |
| 52444763825 | 18112068552, 18112474181, 18112926755 | 18113405315, 18113216458, 18113375305 |
| 52906991212 | 18306405750, 18305836940, 18305652804 | 18304679164, 18305198003, 18306376193 |

The one uncovered mutation is `internal/authz/method_map.go:11:28`, `tenantRPC:ARITHMETIC_BASE#1`. Both tested revisions declare `type rpcScope uint8` and `tenantRPC rpcScope = iota + 1`. Gremlins v0.8.0's arithmetic-base operator replaces `+` with `-`, so the first constant would evaluate to -1, outside uint8. This suggests a compile-invalid mutation not exercised by runtime coverage instrumentation, but the pinned Go compiler was not available during reconciliation. Retain the reported NOT COVERED classification until confirmed by an isolated compile test; do not reclassify or add a meaningless numeric assertion just to raise the score. CL-075 remains partial; no promotion is implied.
