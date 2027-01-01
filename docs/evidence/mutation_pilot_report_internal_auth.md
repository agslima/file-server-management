# File Engine authentication mutation pilot

This local, advisory pilot covers `file-engine/internal/auth`. It includes JWT
verification, gRPC and HTTP authentication, ACL resolution and PostgreSQL tenant
membership. [CL-075](../capability-ledger.md) now tracks separate Auth and
[AuthZ](mutation_pilot_report_internal_authz.md) jobs in the same advisory
workflow. Auth requires its PostgreSQL prerequisite and uses two workers with
a 15-second minimum timeout per mutant. The expanded workflow still needs
hosted evidence.

## Shared workflow local validation

On 2026-12-22, a local harness ran the composite action's shell steps
sequentially against the working tree based on `40bd18cc46ec49dcbb35774dea4d2ab497f49856`.
It used Go 1.27.5, Gremlins v0.8.0 and a disposable PostgreSQL 16 instance
for Auth. All nine PostgreSQL tests passed without skips on each attempt.

| Package | Generated per completed run | Killed | Non-viable | Completed run times (seconds) |
| --- | ---: | ---: | ---: | --- |
| Auth | 81 | 78 | 3 | 150.83, 102.08, 94.09 |
| AuthZ | 14 | 11 | 3 | 18.06, 10.17, 10.27 (retry) |

The original third AuthZ attempt was inconclusive. Two mutants timed out
while another Go build was active. A separate retry after the build finished
matched the first two runs. For each package, mutant IDs, locations and
statuses matched across the three completed runs, with no survivors or
uncovered mutants. Hosted job isolation, service startup and artifact upload
still require verification under CL-075. The earlier evidence below predates
subsequent refactors.

## Phase 4 reference and Phase 5 review

The [Phase 4 reference](mutation-internal-auth/phase4-auth.json) contains 84
mutants, with 78 killed, three surviving and three non-viable. The
[first run](mutation-internal-auth/phase4-timeouts.json) and
[retry](mutation-internal-auth/phase4-retry-timeouts.json) were inconclusive
with 28 and two timeouts respectively. The remaining timeouts involved inverted
query error checks that could strand open rows. The PostgreSQL fixture now
bounds the wait for pool cleanup and reports outstanding connections.

Review of the three survivors at revision `40bd18cc46ec49dcbb35774dea4d2ab497f49856`
found redundant decisions. Phase 5 removed the redundant code. It did not
suppress mutation operators or count equivalent mutants as kills.

| Original location | Reason for equivalence | Regression evidence |
| --- | --- | --- |
| `grpc_interceptor.go:20` (unary) | In gRPC Go v1.87.0-dev, `metadata.FromIncomingContext` lowercases keys and `MD.Get` lowercases the lookup. Repeating the lookup with a capital A returns the same values. | Uppercase, mixed-case and lowercase credentials reach the handler with identity and roles. Missing metadata or credentials return `Unauthenticated` before the handler runs. |
| `grpc_interceptor.go:55` (stream) | The stream uses the same metadata operations. Negating the first empty-slice check only changes when the duplicate lookup runs. | The stream tests exercise the same header spellings and rejection cases, including expired tokens and invalid signatures. They check handler error propagation. |
| `resolver.go:28` (ancestor paths) | The empty string already lacks a leading slash. For relative input, trimming leading slashes has no effect. The mutant also rewrites absolute paths, but removing leading slashes and prefixing one produces the same result after `path.Clean`. | Path tables cover whitespace, root, repeated separators, relative paths, backslashes and parent segments. A local differential test compared the original and revised ancestor lists. |

The differential check used a temporary Go test overlay with the original
`parentPaths` function renamed. It compared every ordered result using
`slices.Equal` over all sequences of zero through six elements from
`{"a", "/", "\\", ".", "..", " ", "é", "\x00"}`. All 299,593 comparisons
matched. This is bounded evidence for ACL path ordering. Storage confinement
and traversal rejection remain separate checks.

## Reproduction

The working tree used the Phase 4 revision above plus the Phase 5 changes to
[the interceptors](../../file-engine/internal/auth/grpc_interceptor.go),
[the resolver](../../file-engine/internal/auth/resolver.go) and their tests.
The source fingerprint includes every Go file in the package, including tests.
From `file-engine/`, use `LC_ALL=C sha256sum internal/auth/*.go | sha256sum`
with C locale filename ordering.

| Component | Version | Binary SHA-256 |
| --- | --- | --- |
| Go | 1.27.3 linux/amd64 | `5f5eb6d0b2fb6aa0bb5d5f8c5f1c944e0de955c925f0111af92a9d8f79680b5b` |
| Gremlins | v0.8.0 from Go module metadata | `ae33a4cd68b530826648dfe00688defcc72e963583f679517512c309861f1f42` |

Use a disposable PostgreSQL database with temporary table privileges.
These runs used PostgreSQL 16.16 and one session per fixture. Supply
`FILEENGINE_TEST_POSTGRES_DSN` through the environment. Without it the live
database tests skip and the results cannot be compared to these campaigns.
Run the following from `file-engine/` and inspect the verbose output for skips.
Run the campaigns sequentially with no concurrent Docker builds.

```bash
set -eu
: "${FILEENGINE_TEST_POSTGRES_DSN:?set a disposable PostgreSQL test DSN}"
go test -count=1 -v ./internal/auth ./tests/integration -run '^TestPostgres'
go test -count=1 -cover ./internal/auth
go test -race -count=1 ./internal/auth ./internal/authz
go vet ./internal/auth ./internal/authz
out=$(mktemp -d)
echo "$out"
for i in 1 2 3; do
  dir="$out/attempt-$i"
  mkdir "$dir"
  go version -m "$(command -v gremlins)" | grep -F 'github.com/go-gremlins/gremlins' >"$dir/tool.txt"
  grep -q 'v0.8.0' "$dir/tool.txt"
  LC_ALL=C sha256sum internal/auth/*.go | sha256sum >"$dir/source.sha256"
  result=0
  timeout 15m gremlins unleash ./internal/auth --workers=2 --timeout-min=15s \
    --output="$dir/mutation-report-internal-auth.json" >"$dir/run.txt" 2>&1 || result=$?
  printf 'Gremlins exit code: %s\n' "$result" >"$dir/outcome.txt"
  tail -6 "$dir/run.txt"
  test "$result" -eq 0
done
```

## Verification scope and limitations

The File Engine maintainers own follow-up for this local run on 2026-12-22 in
`agslima/file-server-management`. The change is **R3 / L4** because the gRPC
identity and ordered ACL paths feed the final authorization decision.

- **INV-AUTHZ.** Missing or invalid credentials must stop before the handler.
  A valid call must pass the authenticated subject and roles to the same
  handler exactly once. Both interceptor tests cover malformed, expired and
  incorrectly signed tokens, propagation of downstream errors and valid calls.
  The authorization layer still checks user decisions before role decisions
  at each path and denies on batch lookup failure. The PostgreSQL cases cover
  incomplete reads, malformed permissions and an inherited deny overriding an
  admin role.
- **INV-TENANT.** Authenticated identity alone cannot establish membership.
  The PostgreSQL fixture checks isolation between users and tenant memberships.
  The OIDC scenario exercises a permitted request and denial of an unmapped
  tenant.
- **INV-PATH.** A change to ancestor ordering could select a different ACL.
  The equivalence argument above covers lexical normalization for the ACL
  lookup. The enforcement layer remains responsible for rejecting invalid
  client paths. No filesystem operation, symlink handling or tenant-selection
  rule changed.

The exact ledger commands for CL-012, CL-014 and CL-015 passed before and
after the edit. The focused command
`go test -count=1 ./internal/auth -run '^(TestParentPaths|TestGRPCAuthInterceptors)$' -v`
passed with the expanded tables against both implementations.
`./file-engine/scripts/dev.sh` passed, including the proto mirror, baseline
packages and async folder flow. The reproduction block's Go checks passed,
including all nine top-level PostgreSQL tests without skips. Package statement
coverage was 92.3% before and 92.2% after removing redundant code. Statement
coverage and mutation coverage have different denominators.

The earlier changes include issuer and verifier configuration tests
(`a2b7c6e`), interceptor tests (`0885279`), synchronized JWKS cache access
(`fbdd07f`) and fail-closed PostgreSQL ACL reads (`40bd18c`). These campaigns
exercise their combined state. They cannot establish that every security
fault would be detected or that other packages have the same test sensitivity.
No new formal model was introduced. Implementation, adversarial self-review
and verification were performed by the same AI assistant. Independent human
review was unavailable. Human maintainer acceptance remains outstanding.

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

The Auth prerequisite JSONL records show 16 passing named tests/subtests and zero skips in each of the six Auth attempts. These results establish a repeated hosted baseline for the disposable PostgreSQL integration scope. See the [AuthZ report](mutation_pilot_report_internal_authz.md) for the remaining uncovered enum mutation. CL-075 remains partial; no promotion is implied.
