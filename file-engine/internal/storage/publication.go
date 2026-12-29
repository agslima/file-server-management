package storage

import (
	"context"
	"io"
	"time"
)

// PublicationStore is implemented only by adapters able to fence every
// namespace mutation and verify both generations at the point of removal.
type PublicationStore interface {
	WriteGeneration(context.Context, string, io.Reader, string) error
	RetireGeneration(context.Context, PublicationIdentity) error
	WithReceipts(context.Context, func(Receipts) error) error
}

type PublicationIdentity struct {
	Stage, Destination, Operation, Digest string
	Size                                  int64
}

// Receipts is exclusively owned for the duration of WithReceipts.
// Read returns nil for an absent record. Replace must persist before returning.
type Receipts interface {
	Read(string) ([]byte, error)
	Replace(string, []byte) error
	Keys() ([]string, error)
	// Session indexes are lookup hints, never retirement evidence or inventory.
	SessionReceipt(index string) (string, error)
	IndexSession(index, receipt string) error
}

// UnpublishedStageStore can verify and remove a terminal generation without
// requiring a published head. The caller owns the stage and receipt lock.
type UnpublishedStageStore interface {
	DiscardUnpublished(context.Context, PublicationIdentity) error
}

// PublicationVerifier holds the namespace lock until persist returns. The
// caller already holds the receipt lock. Missing heads only qualify when the
// journal independently proves no writer could have begun publication.
type PublicationVerifier interface {
	WithPublicationEvidence(ctx context.Context, id PublicationIdentity, expectAbsent bool, persist func() error) error
}

// StageOwnerStore attaches ownership before a stage becomes visible. The
// lease excludes other scans, resolutions and sweeps until release or exit.
type StageOwnerStore interface {
	WriteOwnedStage(context.Context, string, io.Reader, string, func() ([]byte, error)) (StageLease, error)
	ClaimStage(context.Context, string) (StageLease, []byte, error)
}

type StageLease interface {
	io.Closer
	SaveOwner([]byte) error
	// Hold namespace ownership and verify the leased generation and absence of its own published head.
	WithUnpublishedStage(context.Context, PublicationIdentity, func() error) error
	DiscardExpired(context.Context, PublicationIdentity, time.Time, func() error) error
}
