# Upload Scan-Gate Model and Implementation Conformance

[//]: # (owner: Security Architecture)
[//]: # (review_cadence: Per release)
[//]: # (last_reviewed: 2026-12-29)

## 1. Decision and bounded question

This Stage 6E pilot, reconciled in Stage 7A.4, models **INV-LIFECYCLE** at the Go File Engine scan-to-promotion boundary. The question is:

> Can a new publication (initial upload, quarantine restoration or DLQ retry) expose bytes other than the selected, original-identity-verified snapshot after a complete, fresh clean scan?

The model deliberately excludes authentication, tenant resolution, authorization, path confinement, scanner internals, distributed queue behavior, backend-specific atomicity, audit durability, and Laravel business validation. Those concerns remain governed by their own invariants and claims.

TLA+/TLC is selected over Lean because this is a small transition-system question involving state changes, retries/re-scans, and a stale-verdict counterexample. The goal is exhaustive exploration of a bounded state space, not a theorem about arithmetic or a proof of the Go implementation.

## 2. Reviewed policy decisions and assumptions

| Item | Model treatment / boundary |
|---|---|
| Required scan policy | Fixed mandatory clean scanning for all three operations. API startup rejects disabled/invalid settings (CL-079); explicit dev/test simulation is not evidence of malware detection. Direct service constructors accepting disabled policy are outside this scope. |
| Policy and identity | One logical upload, original expected size/SHA-256 abstracted as identity 1. Distinct identities denote different bytes; hash collision, metadata forgery and policy changes are excluded. |
| Mutable staged content | May change to identity 2 before or after snapshot acquisition. Verification before acquisition rejects mismatch; after acquisition, the original verified snapshot remains eligible, even if the staging path changes. |
| Snapshot and scanner | Selection abstracts successful copy, size/digest verification and private descriptor isolation. The scanner must be trusted, consume all bytes and return an authentic verdict for them. Raw partial clean, infected, unknown, error, unavailable, timeout and malformed outcomes are modeled. The current ClamAV adapter streams bytes via INSTREAM and configures remote TLS; live peer identity, certificates, deployment and detection efficacy are separate operational assumptions. |
| Recovery | A new restore or DLQ retry resets scan evidence, independent of the legacy restoration flag. The current recovery entry must still match at commit; deletion/replacement or terminal DLQ resolution invalidates it. This abstracts local stage pins, path reservation and metadata checks, not cross-replica fencing. |
| Publication | A successful visibility event publishes the selected snapshot. Storage failure with no visibility and cancellation before commit can abandon the attempt. Atomic write/generation semantics and ambiguous failures after visibility are environmental contracts, not proved here. |
| Already-published replay | A verified receipt/idempotent replay may report an existing result without writing new bytes; it is not a new publication. Receipt authenticity, validation, persistence and retirement are outside this model. |
| Liveness | No progress, availability, recovery durability, retry fairness or eventual success is promised. |

## 3. Model vocabulary and transitions

Path: [UploadScanGate.tla](models/upload-scan-gate/UploadScanGate.tla).

The finite model tracks one logical upload, two content identities (`MaxVersion = 2`), and a single active operation at a time:

- `phase`: staged, selected, scanned, quarantined, stopped or published.
- `operation`: upload, restore or retry.
- `stageVersion`: mutable staging bytes; `snapshotVersion`: selected private bytes; `scannedVersion`: identity corresponding to the raw scan result; `publishedVersion`: newly visible bytes. Zero means absent for the last three fields.
- `verdict`, `complete` and `fresh`: raw result, complete consumption and evidence from the current operation; `historicalClean` records only the existence of a prior complete clean result, not an authorization token.
- `currentRecovery`: an abstract local entry-generation/eligibility check, invalidated by competing metadata replacement/deletion or DLQ resolution.

| Transition | Meaning |
|---|---|
| `ReplaceStagedContent` | Attacker/environment changes staging bytes, without altering a selected snapshot. |
| `SelectVerifiedSnapshot` | Select only the original identity; errors or mismatches cannot select bytes in the positive model. |
| `ScanResult` | Read the selected snapshot; a retry after a retryable failure rereads the same identity. Raw clean with incomplete consumption is not accepted. Exact retry counts, backoff and deadlines are abstracted. |
| `Abandon` | Acquisition failure, rejection, pre-commit cancellation or unsuccessful publication without visibility; discard per-operation scan evidence. May stop or leave a retry-eligible quarantine. A clean initial upload with publication failure stops rather than fabricating a DLQ entry. |
| `BeginRecovery` | Start restoration or DLQ retry from quarantine, reset scan evidence and acquire a fresh snapshot. |
| `InvalidateRecovery` | The selected recovery entry becomes stale; positive promotion denies it. |
| `Promote` | Successful new visibility only after a complete fresh clean result for the selected snapshot and a current recovery entry when applicable. |
| `Idle` | Terminal or quiescent states may stutter. |

A quarantine phase abstracts retry eligibility, not a durable database record. The model overapproximates failures and does not model concurrent successful operations on one target.

## 4. Safety property, mutation controls and non-vacuity

`TypeOK` checks finite domains. `NoUnsafePublication` requires publication presence and phase to agree, and for every new publication requires a complete fresh clean verdict, scanned identity = snapshot identity = published identity = original expected identity, and current recovery metadata for restore/retry. It deliberately does **not** require the mutable staging path to still contain the published bytes.

Normal configuration: `Fault = "none"`. Each negative control changes one fault selector and must violate the unchanged `NoUnsafePublication`:

| Fault | Deliberately weakened behavior |
|---|---|
| publish-stage | Scan private snapshot 1, replace stage with 2, publish stage 2. |
| skip-identity | Accept altered staging identity 2, scan and publish it despite original metadata. |
| allow-incomplete | Accept a raw clean result without consuming all bytes. |
| allow-nonclean | Publish after a non-clean result even if the stream was consumed. |
| reuse-verdict | Reuse a historical clean result without a fresh scan in a recovery attempt. |
| stale-recovery | Publish a clean snapshot after the recovery entry becomes invalid. |
| bypass-gate | Publish a selected snapshot without scanning, representing disabled/bypassed enforcement. |

Four independent reachability witnesses prevent vacuous safety: successful upload, restore, DLQ retry, and successful publication of snapshot 1 despite mutable stage replacement. Each adds a deliberately false invariant to the **unmutated** configuration; TLC must find that exact witness violation. These are existential traces, not unconditional liveness.

## 5. Implementation-conformance map

The reference implementation is main at [`7e33aff`](https://github.com/agslima/file-server-management/commit/7e33aff65dc752d384d007f2c9dd7a537dc43f45). Relevant code and tests:

| Model element | Go/PHP enforcement point | Executable evidence / limits |
|---|---|---|
| Mandatory policy | `internal/di/container.go`; scanner configuration; `UploadPolicy.RequireCleanScan` | CL-079 configuration tests; CL-047 E2E. Does not validate live scanner trust. |
| Snapshot selection | `UploadService.snapshotStagedContent` in `internal/services/upload_service.go` | `TestContentIdentityBindingRejectsChangedStage` (upload, restore, retry): changed bytes denied. The current code unlinks the private temporary file before copying and retains the descriptor. |
| Complete scan | `scanWithRetry`; scanner port; ClamAV INSTREAM adapter | `TestContentIdentityBindingRejectsIncompleteScan`, `TestClamAVScannerReturnsCleanAndInfected`, `TestClamAVRejectsMalformedStreamVerdicts`, `TestUploadRealScannerIntegrationEmitsMetricsAndLogs` (fake TCP scanner), CL-033/040/043. No live detection proof. |
| Fresh recovery | `RestoreQuarantinedObject`, `RetryScanDLQ` call snapshot selection and scan independently; local `pinRescan`, `beginCommit` and metadata checks | `TestRestoreQuarantinedObjectRequiresFreshCleanScan`, `TestRestoreRejectsStaleScan`, CL-055/068; tests are implementation examples, not exhaustive traces. |
| Publish same bytes | `publishSnapshot` uses a section reader on same descriptor; `publishRecorded` in `internal/services/publication.go` passes it to `WriteGeneration`; fallback `Storage.AtomicWrite` | `TestContentIdentityBindingPublishesOnlyScannedSnapshot` (upload, restore, retry); CL-025/037. Live cloud adapter atomicity is not established by the model. |
| Uncertain publication / replay | `publishRecorded`, `replayRecorded`, `ReconcilePublication`, stage ownership/retirement | CL-081/082/084/085/086; local receipt and stage recovery have evolved, but durable DLQ runtime, distributed fencing and ambiguous provider outcomes remain separate under [#509](https://github.com/agslima/file-server-management/issues/509). |
| Laravel forwarding | `backend/app/Services/FileEngineService.php`, `backend/app/Http/Controllers/UploadController.php` | CL-047 E2E; the final publication gate remains in Go. |

Historical implementation evidence: the [File Engine Go Checks job on main](https://github.com/agslima/file-server-management/actions/runs/52594197352/job/162743313616) on 2026-12-29 UTC passed the exact CL-080 selectors (including upload/restore/retry subtests), CL-079 configuration tests, and the fake scanner integration. The same [CI run](https://github.com/agslima/file-server-management/actions/runs/52594197352) passed coverage, lint, ledger and Upload Lifecycle E2E; the old model job was skipped by its path filter. This is evidence on the referenced implementation commit, not formal proof or evidence of the new model's hosted run. The [Capability Ledger](../capability-ledger.md) remains authoritative for claim status.

Primary invariant: INV-LIFECYCLE. Related invariant: INV-MUTATION (visibility boundary). Primary implementation claim CL-080; supporting CL-025, CL-033, CL-037, CL-040, CL-043, CL-047, CL-055, CL-068, CL-079 and the recovery claims above. Traceability is not proof coverage.

## 6. Reproducible analysis

Run from the repository root:

```bash
bash scripts/verification/run-upload-scan-gate-model.sh
```

Requirements: Java 11+, curl, sha256sum. The runner verifies the pinned TLA+ 1.7.4 JAR (TLC 2.19), isolates generated configurations/state files in a temporary directory, checks the normal configuration, then the seven faults and four witnesses. It requires exit code 12 and the exact named invariant violation for each expected failure; other failures or unexpected success fail the suite. It emits `UPLOAD_SCAN_GATE_MODEL_OK` only after all checks pass.

Local Stage 7A.4 run on 2026-12-29 using OpenJDK 21 and the checksum-verified JAR: **3,006 generated states, 318 distinct states, zero queued; no invariant error**. All seven faults produced `NoUnsafePublication` counterexamples; all four witnesses produced their expected violations. The original model (baseline) also passed its positive and single negative case (16 distinct positive states). Hosted evidence for the revised model was inspected: [PR #546 run 52675953802, job 163018275986](https://github.com/agslima/file-server-management/actions/runs/52675953802/job/163018275986), tested merge `3c7940d1efc3cf8b18e9886421911d88009b8913`, artifact 18208429824; [main run 52676600366, job 163020401132](https://github.com/agslima/file-server-management/actions/runs/52676600366/job/163020401132), tested commit `cb0e2ee18275558a21a3adbcdfa4c74d5f601c82`, artifact 18210001336. Both retained logs confirm 3,006 generated states, 318 distinct, zero queued, no positive safety error, all seven named negative counterexamples, all four expected witnesses, and `UPLOAD_SCAN_GATE_MODEL_OK`. These counts describe the finite model, not the number of Go execution paths.

The PR model job and separate weekly/manual workflow remain **advisory**, not dependencies of PR Merge Gate. The existing five-minute timeout and 30-day log retention remain unchanged.

## 7. Limitations and follow-up

- The result checks the bounded abstract model only. The Go/PHP mapping is a manual assurance argument; no automatic refinement or trace-differential proof exists.
- Identity 1 abstracts digest and length verification. Cryptographic collision resistance, snapshot descriptor integrity, trusted scanner/transport, policy stability, and atomic/exact successful publication are assumptions. Real scanner TLS deployment and live cloud tests are not established.
- Recovery freshness and stale-entry denial are scoped to one active operation and local metadata checks. Distributed mutation fencing, durable DLQ restart, ambiguous visibility outcomes, receipt replay/persistence, stage cleanup, capacity, audit and authorization require their own models/evidence. No rollback or crash-liveness guarantee is implied.
- Cancellation is modeled only before the visibility event. A post-visibility failure can require reconciliation rather than imply that no content was published.
- Stage 7A.4 makes no Go/PHP behavioral change and does not promote any capability claim. Review model adequacy again when scanner/policy, recovery or publication contracts change.

Ownership remains Security Architecture, with File Engine maintainers reviewing implementation mappings.
