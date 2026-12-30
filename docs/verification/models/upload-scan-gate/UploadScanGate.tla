-------------------- MODULE UploadScanGate --------------------
EXTENDS Naturals
CONSTANTS MaxVersion, Fault
ASSUME MaxVersion \in Nat /\ MaxVersion >= 2
ASSUME Fault \in {"none", "publish-stage", "skip-identity",
                 "allow-incomplete", "allow-nonclean",
                 "reuse-verdict", "stale-recovery", "bypass-gate"}

\* One logical upload with expected size/digest represented by identity 1.
\* Mutable staging bytes and a selected private snapshot are distinct.
VARIABLES phase, operation, stageVersion, snapshotVersion, scannedVersion,
          verdict, complete, fresh, historicalClean, currentRecovery, publishedVersion
vars == <<phase, operation, stageVersion, snapshotVersion, scannedVersion,
          verdict, complete, fresh, historicalClean, currentRecovery, publishedVersion>>
Recovery == operation \in {"restore", "retry"}
ExpectedVersion == 1
NoScan == /\ scannedVersion = 0 /\ verdict = "none"
          /\ complete = FALSE /\ fresh = FALSE

Init ==
    /\ phase = "staged"
    /\ operation = "upload"
    /\ stageVersion = ExpectedVersion
    /\ snapshotVersion = 0
    /\ NoScan
    /\ historicalClean = FALSE
    /\ currentRecovery = TRUE
    /\ publishedVersion = 0

ReplaceStagedContent ==
    /\ phase \in {"staged", "selected", "scanned", "quarantined"}
    /\ stageVersion < MaxVersion
    /\ stageVersion' = stageVersion + 1
    /\ UNCHANGED <<phase, operation, snapshotVersion, scannedVersion,
                   verdict, complete, fresh, historicalClean, currentRecovery, publishedVersion>>

SelectVerifiedSnapshot ==
    /\ phase = "staged"
    /\ (stageVersion = ExpectedVersion \/ Fault = "skip-identity")
    /\ snapshotVersion' = stageVersion
    /\ phase' = "selected"
    /\ UNCHANGED <<operation, stageVersion, scannedVersion, verdict,
                   complete, fresh, historicalClean, currentRecovery, publishedVersion>>

\* Acquisition failure, cancellation before commit, or rejected scan.
\* Quarantine is an abstraction of an unpublished, retry-eligible outcome;
\* persistence failure may instead stop the operation (no liveness claim).
Abandon ==
    /\ phase \in {"staged", "selected", "scanned"}
    /\ phase' \in {"quarantined", "stopped"}
    /\ (operation = "upload" /\ verdict = "clean" /\ complete
        => phase' = "stopped")
    /\ snapshotVersion' = 0
    /\ scannedVersion' = 0
    /\ verdict' = "none"
    /\ complete' = FALSE
    /\ fresh' = FALSE
    /\ historicalClean' = (historicalClean \/ (verdict = "clean" /\ complete /\ fresh))
    /\ UNCHANGED <<operation, stageVersion, currentRecovery, publishedVersion>>

BeginRecovery(op) ==
    /\ phase = "quarantined"
    /\ currentRecovery
    /\ op \in {"restore", "retry"}
    /\ operation' = op
    /\ phase' = "staged"
    /\ snapshotVersion' = 0
    /\ scannedVersion' = 0
    /\ verdict' = "none"
    /\ complete' = FALSE
    /\ fresh' = FALSE
    /\ UNCHANGED <<stageVersion, historicalClean, currentRecovery, publishedVersion>>

\* Raw outcomes, including a faulty scanner reporting clean after a short read.
\* A retry of a scanner attempt reads the same selected snapshot from byte zero.
ScanResult(v, consumed) ==
    /\ (phase = "selected" \/ (phase = "scanned" /\
          (verdict \in {"error", "unavailable", "timeout", "malformed"} \/
           (verdict = "clean" /\ ~complete))))
    /\ v \in {"clean", "infected", "unknown", "error", "unavailable",
              "timeout", "malformed"}
    /\ consumed \in BOOLEAN
    /\ (v = "unavailable" => ~consumed)
    /\ phase' = "scanned"
    /\ scannedVersion' = snapshotVersion
    /\ verdict' = v
    /\ complete' = consumed
    /\ fresh' = TRUE
    /\ UNCHANGED <<operation, stageVersion, snapshotVersion,
                   historicalClean, currentRecovery, publishedVersion>>

\* Negative control only: a cached or fabricated old clean verdict for the
\* same bytes is not an explicit fresh scan in the current recovery operation.
ReuseHistoricalClean ==
    /\ Fault = "reuse-verdict"
    /\ Recovery
    /\ historicalClean
    /\ phase = "selected"
    /\ phase' = "scanned"
    /\ scannedVersion' = snapshotVersion
    /\ verdict' = "clean"
    /\ complete' = TRUE
    /\ fresh' = FALSE
    /\ UNCHANGED <<operation, stageVersion, snapshotVersion,
                   historicalClean, currentRecovery, publishedVersion>>

\* Metadata replacement/deletion, or manual resolution of a DLQ entry,
\* invalidates that recovery operation independently of mutable staged bytes.
InvalidateRecovery ==
    /\ phase \in {"staged", "selected", "scanned", "quarantined"}
    /\ Recovery
    /\ currentRecovery
    /\ currentRecovery' = FALSE
    /\ UNCHANGED <<phase, operation, stageVersion, snapshotVersion,
                   scannedVersion, verdict, complete, fresh, historicalClean, publishedVersion>>

Promote ==
    /\ (phase = "scanned" \/ (Fault = "bypass-gate" /\ phase = "selected"))
    /\ (Fault = "bypass-gate" \/
           /\ (verdict = "clean" \/ Fault = "allow-nonclean")
           /\ (complete \/ Fault = "allow-incomplete")
           /\ (fresh \/ Fault = "reuse-verdict")
           /\ (scannedVersion = snapshotVersion))
    /\ (~Recovery \/ currentRecovery \/ Fault = "stale-recovery")
    /\ phase' = "published"
    /\ publishedVersion' = IF Fault = "publish-stage"
                           THEN stageVersion ELSE snapshotVersion
    /\ UNCHANGED <<operation, stageVersion, snapshotVersion, scannedVersion,
                   verdict, complete, fresh, historicalClean, currentRecovery>>

Idle == /\ phase \in {"quarantined", "stopped", "published"}
        /\ UNCHANGED vars

Next ==
    \/ ReplaceStagedContent
    \/ SelectVerifiedSnapshot
    \/ Abandon
    \/ \E op \in {"restore", "retry"} : BeginRecovery(op)
    \/ \E v \in {"clean", "infected", "unknown", "error", "unavailable",
                 "timeout", "malformed"}, consumed \in BOOLEAN :
           ScanResult(v, consumed)
    \/ ReuseHistoricalClean
    \/ InvalidateRecovery
    \/ Promote
    \/ Idle
Spec == Init /\ [][Next]_vars

TypeOK ==
    /\ phase \in {"staged", "selected", "scanned", "quarantined",
                  "stopped", "published"}
    /\ operation \in {"upload", "restore", "retry"}
    /\ stageVersion \in 1..MaxVersion
    /\ snapshotVersion \in 0..MaxVersion
    /\ scannedVersion \in 0..MaxVersion
    /\ verdict \in {"none", "clean", "infected", "unknown", "error",
                    "unavailable", "timeout", "malformed"}
    /\ complete \in BOOLEAN
    /\ fresh \in BOOLEAN
    /\ historicalClean \in BOOLEAN
    /\ currentRecovery \in BOOLEAN
    /\ publishedVersion \in 0..MaxVersion

NoUnsafePublication ==
    /\ (phase = "published") = (publishedVersion # 0)
    /\ (phase = "published" =>
           /\ verdict = "clean"
           /\ complete
           /\ fresh
           /\ scannedVersion = snapshotVersion
           /\ publishedVersion = snapshotVersion
           /\ publishedVersion = ExpectedVersion
           /\ (~Recovery \/ currentRecovery))

\* Intentional false invariants checked separately as reachability witnesses.
\* The positive configuration must NOT include these.
NoUploadPublication == ~(phase = "published" /\ operation = "upload")
NoRestorePublication == ~(phase = "published" /\ operation = "restore")
NoRetryPublication == ~(phase = "published" /\ operation = "retry")
NoSnapshotSurvivesReplacement ==
    ~(phase = "published" /\ stageVersion # publishedVersion)
=============================================================================
