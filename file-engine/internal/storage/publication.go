package storage

import (
	"context"
	"io"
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
}
