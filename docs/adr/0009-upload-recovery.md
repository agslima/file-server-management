# ADR 0009 — PostgreSQL records for upload recovery

- Status: Proposed
- Date: 2026-12-26

## Context

[Issue #509](https://github.com/agslima/file-server-management/issues/509)
records that replacing the API can lose a staged object's destination and
reuse a scan retry ID. The [roadmap](../roadmap.md#milestone-15--durable-mutation-coordination)
also identifies the independent risk of a stale publisher.
[PR A](https://github.com/agslima/file-server-management/issues/520) covers
only the repository. The API still uses process-local state. Follow the
[existing recovery limits](../runbooks/malware-gate-operations.md#recovery-limits).

## Decision proposed

Use the existing pgx pool and PostgreSQL 16. The caller supplies a trusted,
authorized tenant, actor, operation identifier, canonical target, storage
namespace and policy revision. A tenant and operation pair identifies one
intent. PostgreSQL generates a version UUID and derives the private staging
path from tenant and version. The first seal fixes its size and SHA-256.
A matching replay returns existing information. A conflicting replay fails.
Never reconstruct identity from a filename.

Represent scanner-error quarantine by a single durable scan_dlq_entries row
referencing the sealed tenant, version and digest. Its primary key supplies
the opaque scan-dlq-UUID identifier. A unique version constraint serializes
competing inserts. A subsequent query can see the committed winner and
checks the original failure. Only bounded classifications are persisted.
Manual resolution stamps the acting principal and time once. It leaves the
quarantine fact and bytes intact. An infected verdict alone must never be
sent to this scanner-error operation.

Each write and its primary audit insert share one PostgreSQL statement
transaction. A trigger failure rolls back that statement. No scanner or
storage I/O belongs in these transactions. An interrupted client can retry
the same operation and inspect its recorded result. The repository provides
no publication permission. The access layer must reauthorize each lookup,
retry and resolution. Use only trusted schemas on the connection search path.
Restrict runtime roles to required reads and writes without DDL, TRUNCATE,
trigger management or audit modification. The integration fixture exercises
constraints and trigger behavior, not deployment privileges.

## Verification and limits

[CL-081](../capability-ledger.md) is partial. Its R3 / L4 argument is bounded
to the adapter and a durable PostgreSQL database. An unsealed row cannot have
a matching non-null digest. The composite foreign key rejects mismatches.
The unique version and write guards prevent duplicate entries, rebinding
and reopening. An AFTER trigger records the decision before commit.
The PostgreSQL test checks these conditions with independent pools,
competing callers, rejected updates and injected audit failures. Removing
the audit transaction boundary would allow the failed insert to leave a
visible retry. Removing the tenant predicate would disclose another tenant's
record. Both outcomes must fail the test.

These checks address INV-TENANT, INV-PATH, INV-LIFECYCLE, INV-MUTATION and
INV-AUDIT at the repository boundary. INV-AUTHZ still depends on the calling
service. Existing CL-043, CL-055, CL-068, CL-076 and CL-079 retain their scope.
[ADR 0007](0007-upload-staging-and-malware-gating.md) remains in force.

## Migration and rollback

Apply 0005 after tenant and audit migrations. Fresh Compose databases process
the SQL directory on initialization. For an existing database, back up first
and apply the reviewed migration as one transaction with the migration role.
The current migration runner replays all SQL including development seed 0004.
Keep that seed out of production upgrades. Check table ownership, constraints,
triggers and schema permissions before future activation. The migration checks
table origin markers on rerun. These markers cannot detect arbitrary DDL drift.

No backfill, runtime switch or data deletion occurs here. Roll back the code
while retaining the additive schema. Keep orphan bytes isolated until a
trusted mapping exists. No legacy numeric IDs are translated. A future
activation must address both TTL paths, interrupted operations and policy
metadata before permitting retries. Publication requires a fresh verified
scan and exclusive ownership or a storage-enforced fence. A PostgreSQL row
lock alone cannot stop a paused writer from overwriting a destination.

## Alternatives and consequences

A process-local counter can collide after restart. Redis delivery cannot
atomically record an audit decision in PostgreSQL. A separate mutable
quarantine flag would duplicate state across two rows. This design incurs
database writes and retains resolved entries. Retention, retry attempts
after the initial failure, actual API recovery, external audit delivery,
storage durability and distributed publication require separate evidence.
