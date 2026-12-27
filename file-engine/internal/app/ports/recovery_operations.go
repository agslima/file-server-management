package ports

import (
	"context"
	"time"
)

// CandidatePolicy is supplied by the trusted governance boundary. Unknown
// policy is not equivalent to an expired hold.
type CandidatePolicy struct {
	LegalHold   bool
	RetainUntil time.Time
	ExpiresAt   time.Time
}

// RecoveryRequest uses a trusted tenant and actor. The immutable version binds
// the destination, policy revision, stage and digest. Generation prevents ABA.
type RecoveryRequest struct {
	TenantID   string
	ActorID    string
	Action     string
	ReplayKey  string
	VersionID  string
	Generation int64
}

// RecoveryOperation is a database receipt. Only a newly acquired claim may
// start work. Replaying an existing receipt never grants a second execution.
type RecoveryOperation struct {
	RecoveryRequest
	ID       string
	Epoch    int64
	Outcome  string
	Acquired bool
}

// RecoveryCoordinator does not authorize publication or operate on storage.
type RecoveryCoordinator interface {
	PathState(ctx context.Context, tenant, destination string) (RecoveryPath, error)
	TrackCandidate(ctx context.Context, tenant, version string, expected int64, policy CandidatePolicy) (int64, error)
	Claim(ctx context.Context, req RecoveryRequest) (RecoveryOperation, error)
	RecordAttempt(ctx context.Context, op RecoveryOperation, ordinal int32, verdict string) error
	Finish(ctx context.Context, op RecoveryOperation, outcome string) error
}

// RecoveryPath describes the durable namespace state, including an empty
// destination whose previous generation must never be reused.
type RecoveryPath struct {
	Generation       int64
	Epoch            int64
	Tombstone        bool
	CandidateVersion string
	PublishedVersion string
}
