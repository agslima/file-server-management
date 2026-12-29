package services

import (
	"context"
	"time"

	"github.com/agslima/file-server-management/file-engine/internal/app/ports"
	"github.com/agslima/file-server-management/file-engine/internal/storage"
)

const (
	ConfirmedPublication = "confirmed"
	ClosedUnpublished    = "closed_unpublished"
)

func (r *publicationReceipt) validResolution() bool {
	if r.AwaitingWrite {
		return r.Resolution == "" && r.ResolvedBy == "" && r.ResolvedAt.IsZero() && r.PublishedAt.IsZero() && r.Attempts == 0 && r.Meta.CleanupPending
	}
	switch r.Resolution {
	case "":
		return r.ResolvedAt.IsZero() && r.ResolvedBy == ""
	case ConfirmedPublication, ClosedUnpublished:
		return !r.ResolvedAt.IsZero() && r.ResolvedBy != "" && (r.Resolution == ClosedUnpublished) == r.PublishedAt.IsZero()
	default:
		return false
	}
}

// A writer must durably consume the pre-write state before issuing any
// destination write. Closing that state under the same lock fences a paused
// writer. Legacy receipts lack this proof and cannot be closed by absence.
func (s *UploadService) claimPublicationWrite(ctx context.Context, r *publicationReceipt) error {
	return s.publications.WithReceipts(ctx, func(j storage.Receipts) error {
		saved, err := readReceipt(j, r.Key)
		if err != nil {
			return err
		}
		if saved == nil || !saved.AwaitingWrite || *saved != *r {
			return errReceiptMismatch
		}
		r.AwaitingWrite = false
		return r.save(j, r.Key)
	})
}

func (r *publicationReceipt) identity() storage.PublicationIdentity {
	m := r.Meta
	return storage.PublicationIdentity{Stage: m.StagePath, Destination: m.Path, Operation: m.OperationID, Digest: m.Checksum, Size: m.Size}
}

func (s *UploadService) retireReceiptStage(ctx context.Context, r *publicationReceipt) error {
	if r.Resolution != ClosedUnpublished {
		return s.publications.RetireGeneration(ctx, r.identity())
	}
	store, ok := s.publications.(storage.UnpublishedStageStore)
	if !ok {
		return errReceiptMismatch
	}
	return store.DiscardUnpublished(ctx, r.identity())
}

// UncertainOperations returns only IDs for the already authorized exact path.
// Losing the original response must not require reading private journal files.
func (s *UploadService) UncertainOperations(ctx context.Context, target string) ([]string, error) {
	if s.publications == nil || target == "" {
		return nil, errReceiptMismatch
	}
	ids := []string{}
	err := s.publications.WithReceipts(ctx, func(j storage.Receipts) error {
		return visitReceipts(ctx, j, func(_ string, r *publicationReceipt) error {
			if r.Meta.Path == target && r.PublishedAt.IsZero() && r.Resolution == "" {
				ids = append(ids, r.Meta.OperationID)
			}
			return nil
		})
	})
	return ids, err
}

type ReconciliationRequest struct {
	Actor, Target, Operation, CorrelationID string
}

type ReconciliationResult struct {
	Operation      string `json:"operation_id"`
	Resolution     string `json:"resolution"`
	CleanupPending bool   `json:"cleanup_pending"`
}

// Resolve the entire inventory before any mutation. A duplicate operation
// or unreadable record must not leave a partially applied decision.
func findPublication(ctx context.Context, j storage.Receipts, req ReconciliationRequest) (*publicationReceipt, error) {
	var match *publicationReceipt
	err := visitReceipts(ctx, j, func(_ string, r *publicationReceipt) error {
		if r.Meta.OperationID != req.Operation {
			return nil
		}
		if match != nil || r.Meta.Path != req.Target {
			return errReceiptMismatch
		}
		match = r
		return nil
	})
	if err != nil {
		return nil, err
	}
	if match == nil || match.Meta.ScanStatus != ports.MalwareStatusClean {
		return nil, errReceiptMismatch
	}
	return match, nil
}

// ReconcilePublication requires current admin, tenant and destination write
// authorization. Confirmation and closure never publish or remove bytes.
func (s *UploadService) ReconcilePublication(ctx context.Context, req ReconciliationRequest, action string) (ReconciliationResult, error) {
	var result ReconciliationResult
	store, ok := s.publications.(storage.PublicationVerifier)
	if !ok || req.Actor == "" || req.Target == "" || req.Operation == "" {
		return result, errReceiptMismatch
	}
	err := s.publications.WithReceipts(ctx, func(j storage.Receipts) error {
		r, err := findPublication(ctx, j, req)
		if err != nil {
			return err
		}
		if action == "retire_unpublished" {
			if r.Resolution != ClosedUnpublished {
				return ErrPublicationUncertain
			}
			if err := s.retryRecordedRetirement(ctx, j, r, req.Actor); err != nil {
				return err
			}
		} else if err := r.resolve(ctx, store, j, req, action); err != nil {
			return err
		}
		result = ReconciliationResult{Operation: req.Operation, Resolution: r.Resolution, CleanupPending: r.Meta.CleanupPending}
		return nil
	})
	return result, err
}

func (r *publicationReceipt) resolve(ctx context.Context, store storage.PublicationVerifier, j storage.Receipts, req ReconciliationRequest, action string) error {
	var resolution string
	switch action {
	case "confirm":
		resolution = ConfirmedPublication
	case "close_unpublished":
		resolution = ClosedUnpublished
	default:
		return errReceiptMismatch
	}
	if r.Resolution == resolution {
		// Rename may have succeeded before directory sync failed. Rewrite
		// the original decision under the journal lock, including its actor.
		return r.save(j, r.Key)
	}
	if r.Resolution != "" || !r.PublishedAt.IsZero() || !r.Meta.CleanupPending || r.Attempts != 0 || r.AwaitingWrite != (resolution == ClosedUnpublished) {
		return ErrPublicationUncertain
	}
	return store.WithPublicationEvidence(ctx, r.identity(), r.AwaitingWrite, func() error {
		r.AwaitingWrite = false
		r.Resolution, r.ResolvedBy, r.ResolutionCorrelation = resolution, req.Actor, req.CorrelationID
		r.LastActor = req.Actor
		r.ResolvedAt = time.Now().UTC()
		if resolution == ConfirmedPublication {
			r.PublishedAt = r.ResolvedAt
		}
		return r.save(j, r.Key)
	})
}
