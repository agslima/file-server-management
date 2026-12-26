# ADR 0010 — Recovery operations and protected cleanup

- Status: Proposed
- Date: 2026-12-26

## Context and scope

[Issue #509](https://github.com/agslima/file-server-management/issues/509)
requires recovery across replacement. [ADR 0009](0009-upload-recovery.md)
establishes immutable identities for private versions and scanner failures.
Two processes can still read the same open entry. Manual resolution, retry,
replacement and cleanup must agree on who can act. PR B covers the PostgreSQL
coordinator in isolation. The running API and both cleanup routes remain
process-local. Keep the [operational limits](../runbooks/malware-gate-operations.md#recovery-limits).

## Decision proposed

Use short PostgreSQL 16 transactions at READ COMMITTED on the primary.
Require trusted tenant and actor, canonical paths, bounded request contexts
and known policy. Keep all scanner, network and storage calls outside locks.
Authorize every action and replay at the service boundary. The coordinator
assumes participating writers and restricted database roles.

The history trigger protects receipt identity and permitted outcome changes.
Only the coordinator checks the clean attempt, updates candidate state and
writes the primary completion audit in one transaction. Give operation and
candidate writes only to the trusted coordinator identity. Never share its
credentials with resolvers, independent sweepers or reporting jobs. A replay
receipt cannot authorize Finish. Never reconstruct Acquired from client input.

1. Track only a sealed scanner failure. Use the expected generation recorded
   by the caller before its work began. Never refresh a stale expectation to
   force an installation. Lock the tenant and path row before changing the
   current candidate. Superseding an idle candidate closes its retry and
   preserves its private version. An outstanding owner blocks replacement.
   Keep the published predecessor separate. No API here publishes a head.
2. Lock the path, look up the tenant, actor, action and replay key, then lock
   the candidate and DLQ row for a new decision. Version and generation bind
   the request to its immutable target, digest and policy revision. Reject
   conflicting reuse. A matching replay returns the stored operation and
   outcome with Acquired false, including after a lost response. Only a newly
   committed claim returns Acquired true. Treat it as a trusted in-process
   instruction, never as an authorization credential supplied by a client.
3. A retry needs an open entry on the current generation. Manual resolution
   locks the same entry and rejects a live or uncertain owner. It closes
   retry only. A separately authorized restore still needs a fresh scan.
   Lock the operation to append consecutive attempt ordinals. Duplicate
   reports must match. Only error and timeout allow another attempt in the
   same operation. The scanned result needs a recorded clean observation.
   It gives no permission to promote, resolve or delete anything.
4. Cancel or policy expiry explicitly retires an idle version and closes its
   retry. Expiry also needs its deadline. Round policy deadlines up to UTC
   microseconds to avoid early release. Retiring the current candidate
   advances the generation and leaves a tombstone if there is no published
   head. Retiring a superseded version leaves the current binding intact.
   Claim cleanup by exact version through the same action for direct TTL
   and lifecycle callers. Require a retired, resolved, unowned version,
   elapsed retention, no legal hold and no reference from the published
   head. Age, resolution or supersession alone never suffices.
5. Commit decisions with their primary audit event. Recheck the stored
   operation, version, actor, generation and claim epoch on completion.
   Only confirm removal after verifying the external effect. A crash after
   claim or an uncertain effect blocks a new owner indefinitely. Reconnect
   and replay the same request to inspect its state. Keep bytes protected
   for reconciliation. There is no automatic takeover or lease expiry.

## Bounded R3 / L4 argument

[CL-082](../capability-ledger.md) is partial. For INV-TENANT and INV-PATH,
the version foreign keys bind the tenant and canonical destination. For
INV-MUTATION and INV-LIFECYCLE, initially no owner exists. The path lock
orders generation changes and claims. A partial unique index admits at most
one claimed or uncertain operation per version. Each completion locks its
own receipt and either preserves exclusion or records an immutable terminal
result. A stale, duplicate or uncertain claim cannot become a fresh grant.
The retirement predicate is the sole route to a cleanup claim. For INV-AUDIT
a failed primary event rolls back the transaction, including DLQ resolution.

Without the DLQ row lock a retry could observe an open entry, pause, let
manual resolution commit and then acquire it. Without explicit retirement
both sweepers could select a still-recoverable stage by age. Without the
ordinal key a duplicate scanner report could change a denial into success.
TestRecoveryOperationsPostgres exercises these boundaries with separate
pools, reconnect, replay, competing actions, forged epochs, protected states,
audit failure and an unrelated locked path. The ledger requires an actual
race-enabled pass. This is a bounded argument, with no model-checking claim.

## Restricted database roles

Use a trusted schema without runtime CREATE access. Provision a fresh
dedicated owner once, for example `CREATE ROLE recovery_guard NOLOGIN NOINHERIT;`.
Give no runtime role membership in it. Check effective grants, including
inherited roles and default privileges. Only trusted migration administrators
may assume the owner role, replace triggers or create objects in this schema.

After 0005, run the following from the repository root against the intended
database as the migration administrator. Substitute the deployed schema and
owner names. The administrator must be able to transfer function ownership
and replace the guard on replay.

```sh
psql -X -v recovery_schema=public -v guard_role=recovery_guard \
  -f file-engine/db/install_recovery_operations.sql
```

The installer applies 0006 and transfers the security-definer guard in one
transaction. It grants schema usage and SELECT on version_id and owns_version
only, with temporary CREATE for ownership transfer. Running the migration
alone as a privileged account leaves that account as the initial function
owner. Use the installer for production upgrades and replays. Verify the
owner and the resolver's effective privileges before enabling writers.
The resolver retains its 0005 grants and needs no access to the four new
tables. Revoke any direct or inherited grants outside this contract.

The CL-082 restricted-role test requires an isolated PostgreSQL 16 test
administrator able to create temporary roles, assume them and transfer
function ownership. Never grant these privileges to application users.

## Deployment and remaining risks

Apply 0006 after 0005 with the approved migration process. Budget for the
unique index on upload_versions and its table lock. Reapplication recognizes
marked tables and reinstalls guards. Markers are no substitute for a schema
and grants check. Keep additive state on rollback, stop writers and roll
forward if claims exist. Never reset generations or infer legacy destinations.

An interrupted handoff from quarantine to tracking leaves an ineligible
record. Integration must reconcile that gap, recheck current governance
and INV-AUTHZ before effects, bind scans to exact bytes, record denials,
and route both sweepers through this decision. Policy here is a snapshot.
A database epoch cannot stop a paused process writing to storage. Distributed
safety requires enforcement at the visibility boundary across every reader
and writer, with stale-writer tests per adapter. Runtime restart drills,
migration of existing deployments and distributed fencing remain separate.
