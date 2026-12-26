package ports

import (
	"context"
	"errors"
	"time"
)

var (
	ErrRecoveryInvalid  = errors.New("invalid upload recovery input")
	ErrRecoveryMissing  = errors.New("upload recovery record not found")
	ErrRecoveryConflict = errors.New("upload recovery identity or state conflict")
)

// UploadIntent binds a server-authorized operation to its canonical destination.
type UploadIntent struct {
	TenantID         string
	OperationID      string
	ActorID          string
	Destination      string
	StorageNamespace string
	PolicyRevision   string
}

// UploadVersion is sealed once, after a complete private write.
type UploadVersion struct {
	UploadIntent
	VersionID string
	StagePath string
	CreatedAt time.Time
	SizeBytes int64
	SHA256    string
	SealedAt  *time.Time
}

// ScanFailure records the first exhausted scan. A later retry is a separate operation.
type ScanFailure struct {
	Attempts  int32
	ErrorCode string
}

// RecoveryEntry remains quarantined even after manual resolution.
type RecoveryEntry struct {
	Version UploadVersion
	ScanFailure
	ID         string
	CreatedAt  time.Time
	ResolvedAt *time.Time
	ResolvedBy string
}

// UploadRecoveryStore requires a trusted tenant scope for every operation.
// A DLQ identifier conveys no authority to read or publish bytes.
type UploadRecoveryStore interface {
	BeginUpload(ctx context.Context, intent UploadIntent) (UploadVersion, error)
	Seal(ctx context.Context, tenant, version string, size int64, digest string) error
	Quarantine(ctx context.Context, tenant, version, digest string, failure ScanFailure) (RecoveryEntry, error)
	Lookup(ctx context.Context, tenant, id string) (RecoveryEntry, error)
	ListOpen(ctx context.Context, tenant string, limit int) ([]RecoveryEntry, error)
	Resolve(ctx context.Context, tenant, id, actor string) error
}
