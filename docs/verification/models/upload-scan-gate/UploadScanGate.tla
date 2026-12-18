-------------------- MODULE UploadScanGate --------------------
EXTENDS Naturals
CONSTANTS MaxVersion, RequireContentBinding
ASSUME MaxVersion \in Nat /\ MaxVersion >= 2
ASSUME RequireContentBinding \in BOOLEAN
VARIABLES phase, contentVersion, scannedVersion, verdict, publishedVersion
vars == <<phase, contentVersion, scannedVersion, verdict, publishedVersion>>
Init ==
    /\ phase = "staged"
    /\ contentVersion = 1
    /\ scannedVersion = 0
    /\ verdict = "none"
    /\ publishedVersion = 0
ScanClean ==
    /\ phase = "staged"
    /\ scannedVersion' = contentVersion
    /\ verdict' = "clean"
    /\ UNCHANGED <<phase, contentVersion, publishedVersion>>
ScanInfected ==
    /\ phase = "staged"
    /\ scannedVersion' = contentVersion
    /\ verdict' = "infected"
    /\ UNCHANGED <<phase, contentVersion, publishedVersion>>
ScanUnknown ==
    /\ phase = "staged"
    /\ scannedVersion' = contentVersion
    /\ verdict' = "unknown"
    /\ UNCHANGED <<phase, contentVersion, publishedVersion>>
ScanError ==
    /\ phase = "staged"
    /\ scannedVersion' = contentVersion
    /\ verdict' = "error"
    /\ UNCHANGED <<phase, contentVersion, publishedVersion>>
ReplaceStagedContent ==
    /\ phase = "staged"
    /\ contentVersion < MaxVersion
    /\ contentVersion' = contentVersion + 1
    /\ UNCHANGED <<phase, scannedVersion, verdict, publishedVersion>>
Promote ==
    /\ phase = "staged"
    /\ verdict = "clean"
    /\ (RequireContentBinding => scannedVersion = contentVersion)
    /\ phase' = "published"
    /\ publishedVersion' = contentVersion
    /\ UNCHANGED <<contentVersion, scannedVersion, verdict>>
PublishedIdle ==
    /\ phase = "published"
    /\ UNCHANGED vars
Next ==
    ScanClean \/ ScanInfected \/ ScanUnknown \/ ScanError
    \/ ReplaceStagedContent \/ Promote \/ PublishedIdle
Spec == Init /\ [][Next]_vars
TypeOK ==
    /\ phase \in {"staged", "published"}
    /\ contentVersion \in 1..MaxVersion
    /\ scannedVersion \in 0..MaxVersion
    /\ verdict \in {"none", "clean", "infected", "unknown", "error"}
    /\ publishedVersion \in 0..MaxVersion
NoUnsafePublication ==
    phase = "published"
    =>
    /\ verdict = "clean"
    /\ scannedVersion = publishedVersion
    /\ publishedVersion = contentVersion
=============================================================================
