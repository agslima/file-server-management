## 1. Baseline & Environment Record

| Metric / Parameter | Value |
| --- | --- |
| **Target Repository / Module** | `[github.com/agslima/file-server-management/file-engine](https://github.com/agslima/file-server-management/file-engine)` |
| **Scope** | `./internal/authz` (`grpc_authz_interceptor.go`, `path_extract.go`) |
| **Go Version & Digest** | `go1.27.5 linux/amd64` (`174b28eaedab04ef98bf14ee72d24122d14f66fcde618c76028b61d9f88fff91`) |
| **Gremlins Version & Digest** | `v0.8.0` (`f5764b6970f39363dad65fa4c30f0d8b34468f41`) |
| **Unit Test Baseline** | `go test -cover ./internal/authz` → `PASS` (`0.014s`, **50.0%** statement coverage) |
| **Race Detector Baseline** | `go test -race ./internal/authz` → `PASS` (`1.049s`) |
| **Fuzz Baseline** | `FuzzNormalizePath` (`60.537s`, 250,612 execs, 109 corpus entries) → `PASS` |
| **Mutation Command** | `gremlins unleash ./internal/authz --output=mutation-report.json --workers=4` |
| **Mutation Execution Time** | `81.35s` (`1m20s` coverage gathering + `1s` mutation execution)

 |

---

## 2. Go Mutation Tooling Comparison

| Criterion | **Gremlins** (`go-gremlins/gremlins`) | **go-mutesting** (`zimmski` / `avito-tech`) | **ooze** (`gtramontina/ooze`) |
| --- | --- | --- | --- |
| **Go 1.27 Compatibility** | **High.** Uses standard `go/ast`, `go/types`, and `go test -coverprofile` under the hood; works cleanly on Go 1.27.5 as verified in your baseline. | **Low / Fragile.** Original repo is unmaintained; forks (`avito-tech`) lag behind recent Go AST/type-checker changes and often fail on modern generics/stdlib additions. | **Moderate.** Minimalist AST mutator that runs via standard `go test`, making it resilient to Go version bumps, though less actively maintained. |
| **Reproducibility & Speed** | **High.** Uses coverage-guided pruning (skips uncovered lines before mutating), supports `--workers` parallelism, and runs in isolated temp worktrees without dirtying the repo. | **Moderate.** Mutates in-place or via temp copies; lacks modern coverage-guided filtering in older builds, leading to slow runs on larger packages. | **Moderate.** Runs `go test` per mutant sequentially or with basic concurrency; slower than Gremlins on multi-file packages. |
| **Mutation Operators** | Broad set: `CONDITIONALS_NEGATION`, `CONDITIONALS_BOUNDARY`, `ARITHMETIC_BASE`, `INCREMENT_DECREMENT`, `INVERT_NEGATIVES`, `REMOVE_SELF_ASSIGNMENTS`, etc. | Standard set: arithmetic, conditionals, statement removal, and branch/loop mutations. | Small set: primarily arithmetic, conditional, and boolean operator swaps. |
| **CI Integration** | **Native.** Built-in threshold flags (`--threshold-efficacy`, `--threshold-mcover`), `--diff` mode (mutate only changed files vs. a base ref), and zero-config CLI. | **Manual.** Requires custom shell wrappers to parse stdout and fail builds on score regressions. | **Library-based.** Invoked inside a Go test (`ooze.Release(...)`), which blends into `go test` output but complicates standalone CI gating. |
| **Reporting** | Structured JSON (`--output=mutation-report.json`) with exact file, line, column, mutant ID, and status (`KILLED`, `LIVED`, `NOT COVERED`, `NOT VIABLE`). | Plain-text stdout logs only; requires custom regex parsing for dashboards or PR annotations. | Plain-text test failure output; no machine-readable artifact export. |

**Tooling Verdict:** **Gremlins v0.8.0** is the clear choice for this repository. It natively supports Go 1.27.5, isolates mutations safely, exports machine-readable JSON reports, and provides `--diff` and `--threshold-efficacy` flags specifically designed for incremental CI pipelines.

---

## 3. Report-Only Execution Summary (`./internal/authz`)

From `mutation-report.json`:

* **Total Mutants Generated:** 14 (`mutants_total: 12` viable/tracked + 2 not covered; 3 not viable)


* **Killed Mutants:** **8** (`grpc_authz_interceptor.go`: 1; `path_extract.go`: 7)


* **Surviving (`LIVED`) Mutants:** **1** (`path_extract.go:47:16`)


* **Uncovered (`NOT COVERED`) Mutants:** **2** (`grpc_authz_interceptor.go:52:43` and `58:10` inside `authzServerStream.RecvMsg`)


* **Not Viable / Compile-Failed (`NOT VIABLE`):** **3** (`ARITHMETIC_BASE` on string `+` concatenation at `path_extract.go:19` and `72`, which fails type-checking when mutated to `-`)


* **Timeouts / Execution Errors:** **0**


* **Test Efficacy (`Killed / (Killed + LIVED)`):** **88.89%** (8 / 9)


* **Mutator Coverage (`(Killed + LIVED) / Total Viable`):** **81.82%** (9 / 11)



---

## 4. Survivor & Gap Triage Log

### Surviving Mutant (`LIVED`)

| File | Line:Col | Mutant ID & Operator | Mutation Diff (Conceptual) | Classification | Justification & Remediation |
| --- | --- | --- | --- | --- | --- |
| `path_extract.go` | `47:16` | `TenantFromPath:CONDITIONALS_BOUNDARY#1` (`CONDITIONALS_BOUNDARY`)

 | Boundary comparison in `TenantFromPath` mutated (e.g., `<` $\rightarrow$ `<=` or `>` $\rightarrow$ `>=`, such as `len(parts) < 2` $\rightarrow$ `len(parts) <= 2` or `len(tenant) > 0` $\rightarrow$ `len(tenant) >= 0`).

 | **Actionable** (Missing Boundary Test) | In `TenantFromPath` (line 47), three separate `CONDITIONALS_NEGATION` mutants (`#2`, `#3`, `#4`) were killed, proving the boolean branches execute, while the single `CONDITIONALS_BOUNDARY` mutant (`#1`) at column 16 survived. This means unit tests cover inputs well inside and outside the valid range, but lack an exact off-by-one boundary case (e.g., a root path `"/"`, single-segment path `"/tenants"`, or an empty tenant segment `"/tenants//file"`). Add a table-driven unit test in `path_extract_test.go` targeting the exact slice/length boundary on line 47.

 |

### Uncovered Mutants (`NOT COVERED` — Secondary Triage)

While not `LIVED`, these 2 mutants explain why statement coverage is **50.0%** and mutator coverage is **81.82%**:

| File | Line:Col | Mutant ID | Classification | Justification |
| --- | --- | --- | --- | --- |
| `grpc_authz_interceptor.go` | `52:43` & `58:10` | `authzServerStream.RecvMsg:CONDITIONALS_NEGATION#1` & `#2`

 | **Actionable** (Untested Code Path) | `GRPCAuthZInterceptor` (unary) is tested and its mutant at line 31 was killed, but `authzServerStream.RecvMsg` (streaming gRPC authorization) has zero unit test execution. Adding a mock `grpc.ServerStream` test for `RecvMsg` will raise statement coverage well above 50% and exercise both conditional branches.

 |

---

## 5. Pilot Recommendation

**Keep Gremlins as an advisory PR check during the pilot phase** rather than enforcing a hard `--threshold-efficacy` gate immediately:

1. **Eliminate Baseline Noise First:** With only 9 covered mutants in `internal/authz`, a single surviving mutant swings Test Efficacy by **11.11 percentage points** (`88.89%` vs. `100%`). Enforcing a strict percentage gate on small packages causes brittle CI failures whenever a single benign or equivalent boundary mutant appears.


2. **Close the Streaming Gap First:** `authzServerStream.RecvMsg` is currently `NOT COVERED`. Because Gremlins calculates Test Efficacy only over *covered* mutants (`Killed / (Killed + LIVED)`), adding tests for `RecvMsg` could temporarily lower efficacy if new branches lack full assertions—penalizing engineers for writing new tests.


3. **Recommended Rollout Path:**
* **Phase 1 (Now – Advisory PR Check):** Run `gremlins unleash --diff=origin/main --output=mutation-report.json` as a non-blocking GitHub Actions step on PRs touching `internal/authz`, uploading `mutation-report.json` as a build artifact and posting a PR summary comment.
* **Phase 2 (Post-Remediation Gate):** Once the `TenantFromPath` boundary test (`path_extract.go:47`) and `authzServerStream.RecvMsg` tests (`grpc_authz_interceptor.go:52-58`) are merged—bringing baseline efficacy to **100%** and mutator coverage to **100%**—enable `--threshold-efficacy=90` scoped strictly to `--diff=origin/main` so regressions are blocked without penalizing legacy untouched packages.


