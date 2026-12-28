# Upload publication and staging retirement fix plan

Sections 1 and 2 describe the original findings and planned work. The verification sections record the local recovery checks without promoting a capability.
Treat the combined change as R3 / L4. Review INV-AUTHZ, INV-TENANT, INV-PATH,
INV-LIFECYCLE, INV-MUTATION and INV-AUDIT. Use the [ledger](../capability-ledger.md)
for CL-012, CL-015, CL-025, CL-033, CL-043, CL-047 and CL-080 validation.

## 1. High priority — keep local writes private until rename

[AtomicWrite](../../file-engine/internal/adapters/storage/local/local_storage.go#L89)
creates a visible sibling before copying. List enumerates and hashes it, and
Open reads it. [ListObjects](../../file-engine/internal/handlers/grpc_handler.go#L206)
checks the directory. [Download](../../file-engine/internal/server/download_http.go#L12)
checks the requested name. A sibling can inherit read permission even when
the final name has an explicit deny. The stage example selects local storage.
This finding requires access to the alternate name and establishes no
cross-tenant read.

1. Until fixed, isolate writers from untrusted directory readers on affected
   local deployments. Investigate abandoned scratch files and access logs.
   Preserve ambiguous files for review. A prefix match alone cannot establish
   ownership of an existing user file.
2. Start with a deterministic regression test. Pause a controlled reader after
   the first copied chunk, before rename. Verify a member allowed to list and
   read siblings but denied the destination receives no scratch name, metadata,
   checksum or bytes. Exercise both listing and direct access with a known
   scratch name. Use channels and deadlines, never sleeps.
3. In the File Engine local adapter, create scratch files in a service-owned
   private directory on the destination filesystem, outside all addressable
   object roots. Restrict directory access to the service account. Validate
   mount layout and reject symlink aliases and unsafe roots. Fail closed on
   cross-device rename or unavailable private storage. Never copy through a
   visible fallback. Preserve close, cancellation and atomic rename checks.
4. Apply the rule to all AtomicWrite callers. Review Move's fallback, direct
   reads, existence checks, mutations and recursive listing for alternate
   exposure. Preserve legitimate user names beginning with `.tmp-`.
5. Verify old destination or absence throughout the copy, only the complete
   new object after commit, and no visible residue after read, close, cancel
   or rename failure. Test concurrent writers and a process exit before rename.
   Reclaim private orphans only with evidence that no writer still owns them.

## 2. Medium priority — separate publication from retirement

[publishSnapshot](../../file-engine/internal/services/upload_service.go#L661)
returns success after a failed stage delete. FinalizeResumableUpload can replay
cached metadata, and RetryScanDLQ can resolve the scanner failure. Restore and
direct upload share the helper. The [completion response](../../file-engine/internal/server/upload_http.go#L200)
returns completed. The [clean promotion test](../../file-engine/tests/integration/upload_scan_gate_integration_test.go#L96)
expects the stage gone. A clean verdict describes the scan only.

1. Immediately document the live process-local limitation in the malware
   runbook. Check the owning API instance before intervention. Pause both
   age-based sweepers where pending, disputed or unidentified objects could
   be selected. Inventory residual bytes by tenant and stage identity.
   An empty queue after restart proves nothing about storage.
2. Add a storage fault fixture that commits the destination and fails only the
   subsequent stage deletion. Cover resumable completion, direct upload,
   restore and successful scanner retry. Capture existing responses, metadata,
   audit events, DLQ state and remaining bytes before changing behavior.
3. Define an explicit post-commit result. Reserve completed for verified
   retirement. Propose HTTP 202 with a stable operation ID and
   `published_cleanup_pending` for confirmed publication awaiting retirement.
   Agree on compatibility with Laravel and clients before rollout. Update
   schemas, forwarding, idempotency, goldens and API docs together.
   Never return an ordinary pre-commit failure that invites republication.
4. Persist a recoverable intent before the final write, binding tenant,
   actor, operation, destination generation, exact stage identity, size and
   digest. Record publication evidence and retirement separately. If commit
   is ambiguous, preserve both objects and require reconciliation. A database
   transaction cannot atomically commit an external write. Keep the scan
   decision independent from cleanup status, including after DLQ resolution.
5. Give a single File Engine worker or authorized replay exclusive ownership
   of retirement. Retry only conditional deletion of the original private
   version with bounded backoff. Recheck current policy, holds, references
   and ownership. If identity or deletion cannot be verified, keep the work
   pending. Never delete a replacement or overwrite the published object.
   Confirm authoritative absence before completing. Record transitions once,
   expose backlog count, age and bytes, and alert on exhausted retries.
6. Test cancellation after commit, simultaneous replay, replacement, failed
   audit persistence, restart in each transition and a lost delete response.
   Assert one publication, no duplicate usage charge, truthful responses,
   no false completion and recovery without rescanning or republishing.

## Phase 5 verification scope

For the local adapter, the private receipt records intent before rename,
publication after rename and retirement only after verified absence. An
intent without publication evidence blocks same-key replay. A confirmed
receipt can only drive cleanup. Recovery never supplies bytes to the
publisher or a new scanner verdict. The namespace lock serializes the
head check and exact stage unlink with cooperating mutations. A changed
generation or an extra hard link prevents removal even for identical bytes.

Exercise the failure boundaries with the following checks in `file-engine`.

```sh
go test -race ./internal/services -run 'TestConcurrentRetirement|TestRetirement|TestReceiptPersistence|TestResumableRetirement'
go test -race ./internal/server -run TestAdminRetirementRequiresCurrentAuthorization
```

## Phase 6 interruption and audit checks

Run `make go-lint-test` at the repository root. For focused checks, run
these commands in `file-engine`.

```sh
go test -race ./internal/services -run 'TestPublicationProcessRestart|TestRecordedRetirementAfterRescan' -count=1
go test -race ./internal/server -run TestRetirementReplayAfterAuditSinkFailure -count=1
```

The child process exits without running deferred cleanup. The parent opens
the same volume and replays twice with the original key and actor. These
expectations cover INV-LIFECYCLE, INV-MUTATION and INV-AUDIT.

| Last completed step before exit | Expected replay |
| --- | --- |
| Intent persisted before write claim | Preserve the stage. Only explicit closure can fence the original writer. |
| Write claimed before destination write | Preserve the stage and block both decisions if the destination is absent. |
| Destination renamed | Preserve both copies. Require reconciliation because publication evidence is missing. |
| Publication recorded | Retire the exact stage once. |
| Attempt recorded | Respect the retry deadline and recover the outstanding attempt. |
| Stage unlinked | Verify absence and persist completion. |
| Retirement recorded | Return completion without another cleanup attempt. |

The test advances persisted retry deadlines explicitly. No replay can
rescan or publish. The HTTP test fails the immutable file sink, checks the
dead-letter event identity, and verifies one byte charge across pending
and completed replays. This does not demonstrate delivery to an external
audit system. Power loss, raw storage writers, distributed policy changes
and cloud adapter fencing still require separate evidence.

## Local reconciliation verification for issue #524

For INV-MUTATION and INV-LIFECYCLE, the writer must replace its exact
unclaimed intent under the same receipt lock used for closure. Either the
claim wins and closure is forbidden, or closure wins and the writer cannot
claim. Missing destinations alone cannot distinguish a crash from a later
deletion. Legacy intents have no positive proof of an unclaimed write.
Confirmation requires both generations and digests under the namespace
lock until the receipt is saved. The lock order is journal then namespace.
No decision publishes or deletes data. Cleanup rechecks the generations.

For INV-AUTHZ, INV-TENANT and INV-AUDIT, inspect and mutation require
admin access plus current membership and destination authorization. A
successful decision persists the actor, correlation ID and time separately
from later retirement attempts. The event emitter does not acknowledge
external delivery. These checks assume a trusted journal, cooperating
writers, filesystem locks and generation attributes on the same local
volume. They do not establish cloud, raw-writer or power-loss guarantees.

Run in `file-engine` for process exits, concurrent decisions, failed saves,
substituted generations, holds and HTTP authorization.

```sh
go test -race ./internal/services ./internal/server -run 'TestPublicationProcessRestart|TestReconciliation|TestAdminPublicationReconciliation' -count=1
```

## Scoped replay verification for issue #524

**R3 / L4 assurance argument.** Under INV-TENANT and INV-AUTHZ, a client key
alone cannot select another tenant's or actor's result. The HTTP and gRPC
boundaries supply the authenticated effective actor and authorize the
normalized target. For a completed session, the actor, session and key
locate a candidate receipt. The service checks the receipt identity before
returning a path for current write and membership checks. A stale index
without a matching receipt grants no authority.

For INV-LIFECYCLE and INV-MUTATION, the publication key uses the same
tenant, actor and client key for both direct and resumable requests.
The target and session are checked separately so changing them cannot
turn a conflicting retry into a new write. Lookup runs again under the
journal lock before saving intent. A matching legacy receipt keeps its
original key for retirement updates. An unconfirmed intent in either
format blocks publication in that scope. An unrelated scope can proceed.

This assumes stable actor identifiers, unique generated session IDs, a
trusted private journal and cooperating writers. A legacy writer would
miss a v2 intent, so follow the [coordinated rollout](../runbooks/malware-gate-operations.md#scoped-receipt-rollout).
Process-local caches provide no cross-instance exclusion on cloud stores.

Run from `file-engine` to exercise scope collisions, interrupted index
writes, legacy receipts, concurrent writers and revocation after restart.

```sh
go test -race ./internal/services -run 'Test(Scoped|Legacy|PublicationKey|Dangling|ConcurrentRetirement|ReceiptPersistence|ResumableRetirement)' -count=1
go test ./internal/server -run TestScopedCompletionReauthorizesAfterRestart -count=1
```

## Local stage capacity verification for issue #524

R3 / L4 covers CL-025, CL-033, CL-037, CL-043, CL-045, CL-046 and CL-080.
Under INV-MUTATION and INV-LIFECYCLE, cooperating local writers serialize
slot creation, sparse growth, rename and unlink under the namespace lock.
Writes fit within reserved size. Truncating unused space and dropping failed
copies only decrease usage. Rename exchanges a private charge for a visible
one. A lost scan verdict or failed removal cannot erase a file charge.
INV-TENANT and INV-PATH require the normalized tenant and descriptor-relative
inventory. INV-AUTHZ and INV-AUDIT reuse the authorized reconciliation path.
Session admission uses a separate mutex and retains buffered charges until
completion returns. Neither inventory proves physical free space or cloud
object deletion. Verify equal limits and filesystem locking before rollout.

Run `go test -race ./internal/adapters/storage/local ./internal/services ./internal/server -run 'TestStageReservation|TestStageCapacity|TestSessionCapacity|TestAdminDurableStageRecovery'`
from `file-engine`.

## Local stage ownership verification for issue #524

For INV-LIFECYCLE and INV-MUTATION, the local adapter stamps ownership and
the generation on a private file before rename. An exclusive file lock
survives rename and remains held through the scan and publication handoff.
Exit releases the lock but leaves an interrupted stage pending. Retry,
restore, abandonment and both TTL paths claim that same inode. An older
listing cannot authorize a replacement even if the name and digest match.

For INV-TENANT, INV-PATH and INV-AUTHZ, the service validates the tenant,
normalized destination, operation, stage name and durable state. Admin actions
authorize the destination first. A retry or restore must reacquire ownership
and cannot revive an abandoned stage. Cleanup checks the operation and
scoped publication keys under the journal lock, then the policy gate and
namespace lock. The adapter rechecks inode, expiry, head, generation, link
count, size and digest before recording an attempt and unlinking. Under
INV-AUDIT, the record retains the decision actor and time and bounded
attempt history while the stage exists. External audit delivery and the
survival of file attributes through backup or power loss need separate evidence.

The argument assumes trusted storage, consistent policy across replicas and
cooperating writers. No cross-host lease, recovery of an active scan session,
legacy backfill or cloud deletion guarantee follows from the local tests.
Run from `file-engine` for the crash, race and authorization cases.

```sh
go test -race ./internal/services ./internal/server -run 'TestStageOwner|TestTerminalStageSweep|TestSweep|TestDiscardInfectedStageDuringRestore|TestAdminDurableStageRecovery' -count=1
```

## Release gates and boundaries

Ship the local confidentiality fix independently. Before enabling automated
retirement, demonstrate exact-version enforcement for each enabled adapter,
including paused writers and both sweepers. The isolated PostgreSQL coordinator
(CL-081/082) does not manage these live uploads. Its replay conveys no new
execution right. Preserve uncertain ownership and follow the
[reconciliation procedure](../runbooks/malware-gate-operations.md#postgresql-recovery-reconciliation).
Do not infer deletion safety from age or a database epoch.

Keep the [remote scanner mTLS requirement](../deployment-profiles.md#scanner-transport-tb5)
as a separate rollout check. Verify the actual endpoint, client identity,
trust roots and absence of plaintext forwarding. Local TLS tests cannot
establish deployment configuration.

Run the affected ledger commands, local storage contract tests, race-enabled
adapter, service, server and integration tests, then the cross-service upload
contract suite. Record failure-injection results and independent security
review. Update the scan-gate invariant argument and conformance evidence
for intermediate visibility and post-commit states before promoting claims.
