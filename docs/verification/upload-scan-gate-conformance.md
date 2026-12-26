# Upload Scan-Gate Model and Implementation Conformance

[//]: # (owner: Security Architecture)
[//]: # (review_cadence: Per release)
[//]: # (last_reviewed: 2026-12-17)

## 1. Decision and bounded question

This Stage 6E pilot models **INV-LIFECYCLE** at the Go File Engine scan-to-promotion boundary. The question is:

> Can the File Engine publish a staged content version unless that exact version has a clean verdict under the required scan policy?

The model deliberately excludes authentication, tenant resolution, authorization, path confinement, scanner internals, distributed queue behavior, backend-specific atomicity, audit durability, and Laravel business validation. Those concerns remain governed by their own invariants and claims.

TLA+/TLC is selected over Lean because this is a small transition-system question involving state changes, retries/re-scans, and a stale-verdict counterexample. The goal is exhaustive exploration of a bounded state space, not a theorem about arithmetic or a proof of the Go implementation.

## 2. Reviewed policy decisions and assumptions

| Item | Model treatment | Conformance status / limitation |
|---|---|---|
| Required scan policy | `RequireCleanScan = true` for every modeled operation. | Stage 7A.2 wires mandatory clean scans in the API and rejects disable/malformed settings at startup. ClamAV is the default; explicit stub is dev/test only. The [CL-079 configuration tests](https://github.com/agslima/file-server-management/actions/runs/51712008340/job/159858198663) passed on `ec3c684`. |
| Policy mutability | Policy is fixed for the lifetime of one upload. | Runtime policy changes during an upload are outside this model. |
| Scanner identity | Configured scanner is trusted and its response is authentic. | Scanner identity/authenticity and transport integrity are assumed, not proved. Selecting the ClamAV adapter does not prove the remote service is trustworthy; the dev/test stub is simulation only. |
| Verdict semantics | Only explicit `clean` permits promotion. `infected`, `unknown`, and `error` do not. | The Go service blocks every non-clean status when `RequireCleanScan` is true; scanner errors are mapped to `unknown`. |
| Quarantine restoration | Not represented as a separate transition in this pilot. | Stage 7A.1 requires a fresh explicit clean verdict for every restore, independent of the legacy reprocess flag. Service, admin HTTP and in-process worker regression tests are added; execution evidence is pending. |
| Content identity | A verdict is associated with the exact staged content version; content replacement invalidates the verdict. | Stage 7A.3 captures a private snapshot, verifies its size and SHA-256 against staging metadata, streams it to the scanner, and publishes only that snapshot. Execution evidence is pending (CL-080). The model's current version corresponds to the selected snapshot, not the mutable staging path. |
| Staging isolation | Only the upload service and trusted scanner/storage components can access the staged object. | External write isolation and storage immutability are not established by this model. A private quarantine namespace is not, by itself, proof of immutability. |
| Promotion | Publication of the selected snapshot is abstracted as a single transition. | Adapter-specific atomicity, copy/delete semantics, crash recovery, and post-move visibility are outside this pilot. |
| Liveness | No liveness property is claimed. | Scanner availability, retry fairness, and eventual storage success are not assumed. |

The Stage 7A.2 configuration hardening removes the API deployment toggle that could disable scanning. The model still assumes a trustworthy scanner and exact content binding; configuration validation alone does not establish either. See [Deployment profiles](../deployment-profiles.md).

## 3. Model vocabulary and transition system

The TLA+ module is `models/upload-scan-gate/UploadScanGate.tla`.

State variables:

- `phase`: `staged` or `published`.
- `contentVersion`: current staged content version.
- `scannedVersion`: content version to which the most recent scanner verdict applies; zero means no scan.
- `verdict`: `none`, `clean`, `infected`, `unknown`, or `error`.
- `publishedVersion`: content version made visible; zero means unpublished.

Transitions:

- `ScanClean`, `ScanInfected`, `ScanUnknown`, `ScanError`: record a verdict for the current staged version.
- `ReplaceStagedContent`: increments the staged version while preserving the old verdict, modeling stale verdict reuse.
- `Promote`: publishes only after a clean verdict; the positive model also requires the scanned and current versions to match.

`MaxVersion = 2` bounds the content-version domain and is sufficient to explore the stale-verdict case. The state space is intentionally small and finite.

## 4. Properties and counterexample review

- `TypeOK`: all state variables remain in their declared finite domains.
- `NoUnsafePublication`: whenever `phase = "published"`, the verdict is clean, the scanned version equals the published version, and the published version equals the current content version.

The normal TLC configuration sets `RequireContentBinding = TRUE`; the model checker must exhaust the reachable state graph without violating either invariant.

The negative-control configuration sets `RequireContentBinding = FALSE`. The runner expects TLC to find a counterexample: scan version 1 clean, replace staged content with version 2, then publish version 2 using the stale clean verdict for version 1. The negative control is important: it demonstrates that the property and model are capable of detecting the exact stale-verdict hazard rather than merely passing a vacuous model.

No liveness claim is made. A clean scan can be delayed forever, and storage can remain unavailable forever, without violating this safety model.

## 5. Go/PHP implementation-conformance map

| Model element / property | Implementation boundary | Existing executable evidence | Assessment |
|---|---|---|---|
| Required scan policy | `file-engine/internal/di/container.go`; `UploadPolicy.RequireCleanScan`; `docker-compose.yml` | `TestUploadScanGateDirtyPreventsPromotion`; `TestUploadScanGateCleanPromotesObject`; Compose-backed CL-047 E2E; CL-079 configuration tests | Stage 7A.2 wires mandatory scan enforcement and rejects unsafe configuration. CL-079 passed on `ec3c684`. Compose uses an explicit dev-only stub that checks filenames. |
| Scan verdict | `file-engine/internal/services/upload_service.go`; `file-engine/internal/app/ports/malware_scanner.port.go`; ClamAV adapter | `TestUploadRealScannerIntegrationEmitsMetricsAndLogs`; scanner failure/retry tests in CL-043 | Partial: non-clean and scanner-error handling is exercised. Scanner authenticity is assumed. |
| Stage remains unpublished before promotion | `UploadService.UploadStream`; storage adapter | `TestStagedUploadAtomicPromote`; `TestUploadScanGateDirtyPreventsPromotion` | Supported for the tested local adapter and scenarios; not a proof for every storage backend. |
| Clean verdict permits publication | `UploadService.UploadStream` calls `Storage.AtomicWrite` with the verified snapshot after the scan gate | `TestUploadScanGateCleanPromotesObject`; `scripts/e2e/upload_lifecycle.sh` | Behaviorally covered for current test environments. |
| Dirty/unknown/error verdict cannot publish | `RequireCleanScan` gate | Dirty scan integration test; scanner failure/DLQ tests under CL-043 | Dirty and scanner-error paths are tested; unknown/malformed verdict coverage should be reviewed separately. |
| Verdict is bound to exact content version | Scanner port and `UploadService` snapshot/scan/publication sequence | `TestContentIdentityBinding*`; ClamAV INSTREAM protocol tests (CL-080) | Implementation candidate: clean verdict requires complete consumption of the verified snapshot; replacement of the staging path after selection cannot change published bytes. Execution evidence pending. |
| Laravel forwarding | `backend/app/Services/FileEngineService.php`, `backend/app/Http/Controllers/UploadController.php` | CL-047 Compose-backed cross-service E2E | Laravel forwards the workflow; final scan/promotion enforcement remains in Go. PHP is not the authority for this invariant. |
| Storage publication semantics | Storage interface and local/S3/GCS adapters | CL-025, CL-037; adapter contract tests | The model excludes adapter atomicity and crash recovery. CL-043 retry state is process-local. [issue #509](https://github.com/agslima/file-server-management/issues/509) tracks loss of pending scans after API replacement. |

### Relevant claim and invariant traceability

- Primary invariant: `INV-LIFECYCLE`.
- Related invariant: `INV-MUTATION` (truthful publication/commit boundary).
- Primary claim: `CL-047` (public upload lifecycle contract and idempotent completion).
- Supporting claims: `CL-025` (staged write and promote), `CL-033` (malware gate), `CL-040` (real scanner integration), `CL-043` (scanner failure/retry/DLQ handling), `CL-055` (admin restoration), `CL-068` (executor-backed worker restoration), `CL-079` (scanner configuration), and `CL-080` (content-identity binding, pending).

These mappings identify relevant evidence; they do not imply that each claim proves the whole invariant.

## 6. Reproducible analysis

Run:

```bash
bash scripts/verification/run-upload-scan-gate-model.sh
```

Requirements: Java 11+, `curl`, and `sha256sum`. The script downloads the [pinned TLA+ 1.7.4 tools JAR](../../scripts/verification/run-upload-scan-gate-model.sh), verifies its SHA-256 before execution, runs the positive model, and then runs the negative control. It fails if the positive model fails, if the negative control unexpectedly passes, or if the negative run fails for a reason other than the expected `NoUnsafePublication` counterexample.

CI runs this script in a dedicated **advisory** job. It is not a dependency of `PR Merge Gate` and does not change required status checks. The tool build URL and digest are pinned in the script; update them together only after reviewing and recording a new build identity.

## 7. Limitations and follow-up work

1. The model proves only the abstract transition system under its assumptions; it does not prove Go/PHP production code.
2. Stage 7A.3 uses a private process-local snapshot rather than a storage version token. This assumes trusted File Engine processes, private temporary storage, trusted scanner and storage adapters, and integrity of the scanner transport. A replacement before snapshot verification is denied; replacement after verification does not alter the selected bytes. Live cloud adapter publication behavior and temporary storage isolation are not proved.
3. API startup config now requires scanning and restricts simulation to explicit dev/test profiles, but valid syntax does not prove scanner reachability, scanner transport integrity or trust. Direct service constructors used in tests still accept explicit policy values.
4. The model abstracts snapshot publication and does not establish atomicity for local, S3, or GCS backends.
5. Scanner authenticity, policy-version binding, and policy changes during an upload remain outside scope.
6. No property-based/differential test currently links concrete Go execution traces to TLA+ transitions. Existing tests provide example-based conformance evidence only; this is a remaining gap.
7. No liveness, throughput, or availability property is claimed.
8. Stage 7A.1 removes the restoration bypass; Stage 7A.2 addresses unsafe configuration defaults. Stage 7A.3 addresses content-identity binding with focused regression tests awaiting execution; deployed worker executor wiring and durable governance-event persistence remain separate concerns. Explicit restoration model transitions remain follow-up work.

Model execution is advisory. Ownership belongs to Security Architecture with File Engine maintainers reviewing implementation mappings. The model must be re-reviewed when scanner contracts, upload policy, staging storage, or promotion semantics change.
